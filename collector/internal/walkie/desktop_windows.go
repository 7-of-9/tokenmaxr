//go:build windows

package walkie

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
)

// On Windows an SSH login relays itself (it can use the machine's Claude
// login), but it runs outside the owner's desktop and can't see his windows. So
// the tokenmaxr app, in his desktop session, reads Windows Terminal's tabs while
// walkie is looking: `tokenmaxr walkie board` touches walkie-tabs.want in
// tokenmaxr's folder, and while that is fresh the app writes the tabs to
// walkie-tabs.json every few seconds. Both files are this account's own.

const (
	tabsWant  = "walkie-tabs.want"
	tabsFile  = "walkie-tabs.json"
	wantFresh = 30 * time.Second // the app reads tabs while the board asked this recently
	tabsFresh = 20 * time.Second // the board takes tabs written this recently
	scanEvery = 4 * time.Second
)

// ServeDesktop runs in the app until ctx ends.
func ServeDesktop(ctx context.Context, home string, logf func(string, ...any)) {
	h := &uiaHelper{logf: logf}
	defer h.stop()
	var last time.Time
	t := time.NewTicker(400 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		serveKeys(ctx, home, logf)
		st, err := os.Stat(filepath.Join(home, tabsWant))
		if err != nil || time.Since(st.ModTime()) > wantFresh {
			if time.Since(last) > 2*time.Minute {
				h.stop() // nobody has looked for a while
			}
			continue
		}
		if time.Since(last) < scanEvery {
			continue
		}
		last = time.Now()
		tabs, err := windowsTabs(ctx, h)
		if err != nil {
			logf("walkie: tabs: %v", err)
			continue
		}
		b, _ := json.Marshal(map[string]any{"tabs": tabs})
		tmp := filepath.Join(home, tabsFile+".tmp")
		if os.WriteFile(tmp, b, 0o600) == nil {
			_ = os.Rename(tmp, filepath.Join(home, tabsFile))
		}
	}
}

// askDesktop answers "tabs" from the app's last read (and asks it to keep
// reading); the relay ("send") runs in the SSH login itself.
func askDesktop(req desktopReq, out any, timeout time.Duration) bool {
	home, err := paths.DefaultHome()
	if err != nil {
		return false
	}
	if req.Op == "key" || req.Op == "type" {
		return askKey(home, req, out, timeout)
	}
	if req.Op != "tabs" {
		return false
	}
	want := filepath.Join(home, tabsWant)
	now := time.Now()
	if os.Chtimes(want, now, now) != nil {
		_ = os.WriteFile(want, nil, 0o600)
	}
	p := filepath.Join(home, tabsFile)
	st, err := os.Stat(p)
	if err != nil || time.Since(st.ModTime()) > tabsFresh {
		return false
	}
	b, err := os.ReadFile(p)
	return err == nil && json.Unmarshal(b, out) == nil
}

// localTabs reads Windows Terminal's tabs in this process (the app's read, for
// a check; only the desktop session sees the windows).
func localTabs(ctx context.Context) ([]Tab, error) {
	h := &uiaHelper{}
	defer h.stop()
	tabs, err := windowsTabs(ctx, h)
	if tabs == nil {
		tabs = []Tab{}
	}
	return tabs, err
}

func windowsTabs(ctx context.Context, h *uiaHelper) ([]Tab, error) {
	wins, err := h.scan(ctx)
	if err != nil {
		return nil, err
	}
	parent, exe := processes()
	shells := consoleShells(exe)
	var pids []int
	for _, r := range live(claudeDir(os.Getenv)) {
		pids = append(pids, r.Pid)
	}
	for _, c := range agyLive(agyHome(os.Getenv)) { // Antigravity's, so their tabs are paired too
		if c.Pid > 0 {
			pids = append(pids, c.Pid)
		}
	}
	return wtTabs(wins, shells, parent, pids), nil
}

// processes maps every process to its parent and its program's name.
func processes() (map[int]int, map[int]string) {
	parent, exe := map[int]int{}, map[int]string{}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return parent, exe
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		parent[int(e.ProcessID)] = int(e.ParentProcessID)
		exe[int(e.ProcessID)] = windows.UTF16ToString(e.ExeFile[:])
	}
	return parent, exe
}

var (
	user32        = windows.NewLazySystemDLL("user32.dll")
	procGetWindow = user32.NewProc("GetWindow")
	enumMu        sync.Mutex
	enumFound     []windows.HWND
	enumCallback  = windows.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
		var name [64]uint16
		if n, _ := windows.GetClassName(h, &name[0], int32(len(name))); n > 0 && windows.UTF16ToString(name[:n]) == "PseudoConsoleWindow" {
			enumFound = append(enumFound, h)
		}
		return 1
	})
)

// consoleShells lists the shells behind Windows Terminal's panes: each has a
// hidden console window ("PseudoConsoleWindow", counted to the shell's process)
// owned by the Windows Terminal window its tab is in.
func consoleShells(exe map[int]string) []conShell {
	enumMu.Lock()
	enumFound = nil
	_ = windows.EnumWindows(enumCallback, nil)
	found := enumFound
	enumMu.Unlock()
	var out []conShell
	for _, h := range found {
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(h, &pid); err != nil || pid == 0 {
			continue
		}
		owner, _, _ := procGetWindow.Call(uintptr(h), 4) // GW_OWNER
		if owner == 0 {
			continue // a console that no terminal window holds
		}
		out = append(out, conShell{Pid: int(pid), Owner: int64(owner), Created: created(pid), Exe: exe[int(pid)]})
	}
	return out
}

func created(pid uint32) int64 {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var c, e, k, u windows.Filetime
	if windows.GetProcessTimes(h, &c, &e, &k, &u) != nil {
		return 0
	}
	return int64(c.HighDateTime)<<32 | int64(c.LowDateTime)
}

// uiaScript reads, for each request line, every Windows Terminal window's tabs
// through UI Automation and answers one line of JSON. It stays running while
// walkie looks, so the assemblies load once.
const uiaScript = `$ErrorActionPreference = 'SilentlyContinue'
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes
# (PowerShell's names ignore case: no other variable may be called $ts, $ae, ...)
$AE = [System.Windows.Automation.AutomationElement]; $TS = [System.Windows.Automation.TreeScope]
$wc = New-Object System.Windows.Automation.PropertyCondition($AE::ClassNameProperty, 'CASCADIA_HOSTING_WINDOW_CLASS')
$tc = New-Object System.Windows.Automation.PropertyCondition($AE::ControlTypeProperty, [System.Windows.Automation.ControlType]::TabItem)
$ic = New-Object System.Windows.Automation.PropertyCondition($AE::ControlTypeProperty, [System.Windows.Automation.ControlType]::Image)
$sp = [System.Windows.Automation.SelectionItemPattern]::Pattern
while ($null -ne ($line = [Console]::In.ReadLine())) {
  $ws = New-Object System.Collections.ArrayList
  foreach ($w in $AE::RootElement.FindAll($TS::Children, $wc)) {
    $found = New-Object System.Collections.ArrayList
    foreach ($t in $w.FindAll($TS::Descendants, $tc)) {
      $sel = $false; try { $sel = $t.GetCurrentPattern($sp).Current.IsSelected } catch {}
      [void]$found.Add(@{ name = [string]$t.Current.Name; selected = [bool]$sel; icon = [bool]($null -ne $t.FindFirst($TS::Descendants, $ic)) })
    }
    [void]$ws.Add(@{ hwnd = [int64]$w.Current.NativeWindowHandle; tabs = $found })
  }
  [Console]::Out.WriteLine((ConvertTo-Json -InputObject @{ windows = $ws } -Compress -Depth 5))
  [Console]::Out.Flush()
}`

type uiaHelper struct {
	mu   sync.Mutex
	logf func(string, ...any)
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  *bufio.Reader
}

func (h *uiaHelper) start() error {
	u := utf16.Encode([]rune(uiaScript))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	h.cmd, h.in, h.out = cmd, in, bufio.NewReaderSize(out, 1<<20)
	return nil
}

func (h *uiaHelper) stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopLocked()
}

func (h *uiaHelper) stopLocked() {
	if h.cmd == nil {
		return
	}
	_ = h.in.Close()
	_ = h.cmd.Process.Kill()
	_ = h.cmd.Wait()
	h.cmd, h.in, h.out = nil, nil, nil
}

// scan asks the helper for the tabs, starting it if need be; a helper that
// doesn't answer within 10 s is stopped (the next scan starts another).
func (h *uiaHelper) scan(ctx context.Context) ([]uiaWindow, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cmd == nil {
		if err := h.start(); err != nil {
			return nil, err
		}
	}
	type answer struct {
		line string
		err  error
	}
	ch := make(chan answer, 1)
	in, out := h.in, h.out
	go func() {
		if _, err := io.WriteString(in, "scan\n"); err != nil {
			ch <- answer{err: err}
			return
		}
		line, err := out.ReadString('\n')
		ch <- answer{line, err}
	}()
	select {
	case a := <-ch:
		if a.err != nil {
			h.stopLocked()
			return nil, a.err
		}
		var r struct {
			Windows []uiaWindow `json:"windows"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(a.line)), &r); err != nil {
			return nil, err
		}
		return r.Windows, nil
	case <-time.After(10 * time.Second):
		h.stopLocked()
		return nil, errors.New("the UI Automation helper did not answer")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// PressKey presses req.Key in the session's console: it joins the console the
// Claude Code process reads from (Windows Terminal's hidden one for that tab)
// and writes the key press into its input, as the keyboard would. No window is
// needed, so an SSH login can do it.
func PressKey(ctx context.Context, req desktopReq) error {
	type k struct {
		vk, ch uint16
		flags  uint32
	}
	const enhanced, leftCtrl = 0x0100, 0x0008
	keys := map[string][]k{"escape": {{0x1B, 0x1B, 0}}, "enter": {{0x0D, 0x0D, 0}}, "up": {{0x26, 0, enhanced}}, "down": {{0x28, 0, enhanced}},
		"sendnow": {{0x58, 0x18, leftCtrl}, {0x53, 0x13, leftCtrl}}} // ctrl+x ctrl+s, Claude Code's send-now chord
	seq, ok := keys[req.Key]
	if !ok || !Keys[req.Key] {
		return errors.New("not a key walkie presses")
	}
	if req.Pid <= 0 {
		return errors.New("no process for that session")
	}
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	free, attach, write := k32.NewProc("FreeConsole"), k32.NewProc("AttachConsole"), k32.NewProc("WriteConsoleInputW")
	consoleMu.Lock()
	defer consoleMu.Unlock()
	free.Call()
	if r, _, e := attach.Call(uintptr(req.Pid)); r == 0 {
		return errors.New("can't reach that session's console: " + e.Error())
	}
	defer free.Call()
	name, _ := windows.UTF16PtrFromString("CONIN$")
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return errors.New("can't open that session's console input: " + err.Error())
	}
	defer windows.CloseHandle(h)
	// INPUT_RECORD holding a KEY_EVENT_RECORD
	type rec struct {
		eventType uint16
		_         uint16
		down      int32
		repeat    uint16
		vk        uint16
		scan      uint16
		ch        uint16
		ctrl      uint32
	}
	var recs []rec
	for _, key := range seq {
		recs = append(recs, rec{eventType: 1, down: 1, repeat: 1, vk: key.vk, ch: key.ch, ctrl: key.flags}, rec{eventType: 1, down: 0, repeat: 1, vk: key.vk, ch: key.ch, ctrl: key.flags})
	}
	var n uint32
	if r, _, e := write.Call(uintptr(h), uintptr(unsafe.Pointer(&recs[0])), uintptr(len(recs)), uintptr(unsafe.Pointer(&n))); r == 0 || int(n) != len(recs) {
		return errors.New("the key was not taken: " + e.Error())
	}
	return nil
}

var consoleMu sync.Mutex

// A key press must come from the owner's desktop session (an SSH login is
// refused the console: "Access is denied", dragon-reborn 9-Dec-2026). So
// `tokenmaxr walkie key` leaves the request as walkie-key-<id>.req in
// tokenmaxr's folder, the app presses the key and leaves walkie-key-<id>.res.
const keyReqFresh = 20 * time.Second

func askKey(home string, req desktopReq, out any, timeout time.Duration) bool {
	id := strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + strconv.Itoa(os.Getpid())
	reqP, resP := filepath.Join(home, "walkie-key-"+id+".req"), filepath.Join(home, "walkie-key-"+id+".res")
	b, _ := json.Marshal(req)
	if os.WriteFile(reqP+".tmp", b, 0o600) != nil || os.Rename(reqP+".tmp", reqP) != nil {
		return false
	}
	defer os.Remove(reqP)
	defer os.Remove(resP)
	for end := time.Now().Add(timeout); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if b, err := os.ReadFile(resP); err == nil && json.Unmarshal(b, out) == nil {
			return true
		}
	}
	return false
}

func serveKeys(ctx context.Context, home string, logf func(string, ...any)) {
	reqs, _ := filepath.Glob(filepath.Join(home, "walkie-key-*.req"))
	for _, p := range reqs {
		st, err := os.Stat(p)
		b, rerr := os.ReadFile(p)
		_ = os.Remove(p)
		var req desktopReq
		if err != nil || rerr != nil || time.Since(st.ModTime()) > keyReqFresh || json.Unmarshal(b, &req) != nil || (req.Op != "key" && req.Op != "type") {
			continue
		}
		r := Result{OK: true, Delivered: true}
		press := PressKey
		if req.Op == "type" {
			press = TypeText
		}
		if err := press(ctx, req); err != nil {
			r = Result{Said: err.Error()}
		}
		logf("walkie: %s %s to %q: %s", req.Op, req.Key, req.Name, r.Said)
		out, _ := json.Marshal(r)
		resP := strings.TrimSuffix(p, ".req") + ".res"
		if os.WriteFile(resP+".tmp", out, 0o600) == nil {
			_ = os.Rename(resP+".tmp", resP)
		}
	}
}

// TypeText types req.Text into the session's console and presses enter, as
// PressKey presses a key (so only the app, in the desktop session, can). The
// text goes in as a bracketed paste, which Claude Code takes as one piece: a
// line break in it is not an enter.
func TypeText(ctx context.Context, req desktopReq) error {
	if req.Pid <= 0 || strings.TrimSpace(req.Text) == "" {
		return errors.New("no process or no text")
	}
	text := strings.ReplaceAll(strings.ReplaceAll(req.Text, "\r\n", "\n"), "\x1b", "")
	units := utf16.Encode([]rune("\x1b[200~" + text + "\x1b[201~"))
	return writeConsole(req.Pid, func(put func(vk, ch uint16)) {
		for _, u := range units {
			if u == '\n' {
				u = '\r' // inside a paste a carriage return is a line break
			}
			put(0, u)
		}
	}, func(put func(vk, ch uint16)) { put(0x0D, 0x0D) })
}

// writeConsole joins pid's console and writes key presses to its input: the
// first batch, a pause for the program to take it in, then the second.
func writeConsole(pid int, first, then func(put func(vk, ch uint16))) error {
	type rec struct {
		eventType uint16
		_         uint16
		down      int32
		repeat    uint16
		vk        uint16
		scan      uint16
		ch        uint16
		ctrl      uint32
	}
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	free, attach, write := k32.NewProc("FreeConsole"), k32.NewProc("AttachConsole"), k32.NewProc("WriteConsoleInputW")
	consoleMu.Lock()
	defer consoleMu.Unlock()
	free.Call()
	if r, _, e := attach.Call(uintptr(pid)); r == 0 {
		return errors.New("can't reach that session's console: " + e.Error())
	}
	defer free.Call()
	name, _ := windows.UTF16PtrFromString("CONIN$")
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return errors.New("can't open that session's console input: " + err.Error())
	}
	defer windows.CloseHandle(h)
	send := func(fill func(put func(vk, ch uint16))) error {
		var recs []rec
		fill(func(vk, ch uint16) {
			recs = append(recs, rec{eventType: 1, down: 1, repeat: 1, vk: vk, ch: ch}, rec{eventType: 1, down: 0, repeat: 1, vk: vk, ch: ch})
		})
		for len(recs) > 0 {
			n := min(len(recs), 512)
			var wrote uint32
			if r, _, e := write.Call(uintptr(h), uintptr(unsafe.Pointer(&recs[0])), uintptr(n), uintptr(unsafe.Pointer(&wrote))); r == 0 || wrote == 0 {
				return errors.New("the text was not taken: " + e.Error())
			}
			recs = recs[wrote:]
		}
		return nil
	}
	if err := send(first); err != nil {
		return err
	}
	time.Sleep(300 * time.Millisecond)
	return send(then)
}
