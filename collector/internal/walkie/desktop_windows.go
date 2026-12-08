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
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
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
	if req.Op != "tabs" {
		return false
	}
	home, err := paths.DefaultHome()
	if err != nil {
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
