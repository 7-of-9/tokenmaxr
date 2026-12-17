//go:build darwin

package walkie

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
)

// On a Mac an SSH login can neither use the Claude login macOS keeps in the
// Keychain nor script the owner's apps (both belong to his desktop session).
// The tokenmaxr app runs in that session, so `tokenmaxr walkie` over SSH asks
// it, through a unix socket in tokenmaxr's folder (created 0700: only this
// account can reach it), to run the relay and to read Ghostty's tab names.

const desktopSocket = "walkie.sock"

// ServeDesktop runs in the app until ctx ends.
func ServeDesktop(ctx context.Context, home string, logf func(string, ...any)) {
	sock := filepath.Join(home, desktopSocket)
	_ = os.Remove(sock)
	l, err := net.Listen("unix", sock)
	if err != nil {
		logf("walkie: %v", err)
		return
	}
	_ = os.Chmod(sock, 0o600)
	go func() { <-ctx.Done(); l.Close(); _ = os.Remove(sock) }()
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go serveDesktop(ctx, c, logf)
	}
}

func serveDesktop(ctx context.Context, c net.Conn, logf func(string, ...any)) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Minute))
	var req desktopReq
	if json.NewDecoder(io.LimitReader(c, 4*maxMessage+4096)).Decode(&req) != nil {
		return
	}
	var out any
	switch req.Op {
	case "send":
		r := Relay(ctx, claudeDir(os.Getenv), req.Name, req.Mode, req.Text)
		logf("walkie: relayed to %q: ok=%v delivered=%v", req.Name, r.OK, r.Delivered)
		out = r
	case "key":
		r := Result{OK: true, Delivered: true}
		if err := PressKey(ctx, req); err != nil {
			r = Result{Said: err.Error()}
		}
		logf("walkie: key %s to %q: %s", req.Key, req.Name, r.Said)
		out = r
	case "type":
		r := Result{OK: true, Delivered: true}
		if err := TypeText(ctx, req); err != nil {
			r = Result{Said: err.Error()}
		}
		logf("walkie: typed to %q: %s", req.Name, r.Said)
		out = r
	case "tabs":
		out = map[string]any{"tabs": ghosttyTabs(ctx, tabsFirst)}
	default:
		return
	}
	_ = json.NewEncoder(c).Encode(out)
}

// askDesktop sends req to the app and reads its answer into out; false when
// the app is not running (or did not answer in time).
func askDesktop(req desktopReq, out any, timeout time.Duration) bool {
	home, err := paths.DefaultHome()
	if err != nil {
		return false
	}
	c, err := net.DialTimeout("unix", filepath.Join(home, desktopSocket), time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(timeout))
	if json.NewEncoder(c).Encode(req) != nil {
		return false
	}
	return json.NewDecoder(c).Decode(out) == nil
}

var tabCache struct {
	sync.Mutex
	tabs    []Tab     // the last read that worked
	goodAt  time.Time // when it ended
	doneAt  time.Time // when the last read ended, whether it worked or not
	reading bool      // a read is running: never two at once
}

// Ghostty's scripting dictionary: windows (id) > tabs (index, selected, name)
// > focused terminal (name, working directory). Not asked while Ghostty isn't
// running (a "tell" would start it). Fields are split by the unit separator,
// rows by line feeds.
//
// Each property is asked for once a window, for all its tabs together: five
// questions a window. Asked tab by tab (six questions a tab, as it was until
// 0.4.74) the read took 2 to 5 s with the owner's 22 tabs, ran past its 5 s
// limit one time in a few, and walkie then showed the Mac's sessions with no
// tabs, in another order, for up to minutes (measured 17-Dec-2026). Together
// it takes about 0.4 s and gives the same rows.
const ghosttyScript = `if application "Ghostty" is not running then return ""
set out to ""
set sep to (character id 31)
tell application "Ghostty"
	repeat with w in windows
		set wid to id of w
		set idx to index of tabs of w
		set sel to selected of tabs of w
		set nms to name of tabs of w
		set tns to name of focused terminal of tabs of w
		set dirs to working directory of focused terminal of tabs of w
		repeat with i from 1 to count of idx
			set out to out & wid & sep & (item i of idx) & sep & (item i of sel) & sep & (item i of nms) & sep & (item i of tns) & sep & (item i of dirs) & linefeed
		end repeat
	end repeat
end tell
return out`

// ghosttyScriptEach is the same read tab by tab: tried when the read above
// fails (one tab that can't answer a question fails its whole window there).
const ghosttyScriptEach = `if application "Ghostty" is not running then return ""
set out to ""
set sep to (character id 31)
tell application "Ghostty"
	repeat with w in windows
		set wid to id of w
		repeat with t in tabs of w
			set term to focused terminal of t
			set out to out & wid & sep & (index of t) & sep & (selected of t) & sep & (name of t) & sep & (name of term) & sep & (working directory of term) & linefeed
		end repeat
	end repeat
end tell
return out`

// runGhosttyScript runs one of the scripts above; false when it failed or ran
// past its limit. A variable so a test can stand in for osascript.
var runGhosttyScript = func(ctx context.Context, script string, limit time.Duration) (string, bool) {
	cctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	out, err := exec.CommandContext(cctx, "/usr/bin/osascript", "-e", script).Output()
	return string(out), err == nil
}

func parseGhosttyTabs(out string) []Tab {
	tabs := []Tab{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, "\x1f")
		if len(f) == 6 {
			n, _ := strconv.Atoi(f[1])
			tabs = append(tabs, Tab{Term: "ghostty", Window: f[0], Index: n, Selected: f[2] == "true", Name: f[3], Title: f[4], Dir: f[5]})
		}
	}
	return tabs
}

// A read of Ghostty's tabs can take seconds: every question is answered on
// Ghostty's main thread, and on a busy Mac (load over 100 on 17-Dec-2026) the
// five questions a window took 2 to 9 s. So nobody waits for one:
//   - reads run in the background, one at a time, each with tabsLimit, and the
//     next starts no sooner than tabsRest after the last ended (Ghostty is left
//     alone in between), and only when someone asks;
//   - whoever asks gets the last good read at once. It stands for tabsStand
//     while reads fail or run slow: a tab strip a minute old is right nearly
//     always, and an empty one never was (0.4.73 answered "no tabs" after one
//     slow read, and walkie's Mac tabs came and went all day);
//   - after tabsStand without a good read the answer is nil: the board goes out
//     without tabs and the hub decides what to show.
const (
	tabsRest  = 5 * time.Second
	tabsLimit = 20 * time.Second
	tabsStand = 90 * time.Second
	tabsFirst = 5 * time.Second // how long the app's first asker waits for the first read (it gives up at 6 s)
)

// ghosttyTabs is Ghostty's tabs as last read; first is how long to wait for
// the first read when there has been none.
func ghosttyTabs(ctx context.Context, first time.Duration) []Tab {
	tabCache.Lock()
	if !tabCache.reading && time.Since(tabCache.doneAt) >= tabsRest {
		tabCache.reading = true
		go readGhosttyTabs(ctx)
	}
	have := !tabCache.goodAt.IsZero()
	tabCache.Unlock()
	for end := time.Now().Add(first); !have && time.Now().Before(end) && ctx.Err() == nil; {
		time.Sleep(50 * time.Millisecond)
		tabCache.Lock()
		have = !tabCache.goodAt.IsZero()
		tabCache.Unlock()
	}
	tabCache.Lock()
	defer tabCache.Unlock()
	if tabCache.goodAt.IsZero() || time.Since(tabCache.goodAt) > tabsStand {
		return nil
	}
	return tabCache.tabs
}

// readGhosttyTabs is one read: all a window's tabs together, and tab by tab
// only when that fails at once (a script error, not a slow Ghostty: a second,
// slower script would only add to the wait).
func readGhosttyTabs(ctx context.Context) {
	began := time.Now()
	out, ok := runGhosttyScript(ctx, ghosttyScript, tabsLimit)
	if !ok && time.Since(began) < 2*time.Second {
		out, ok = runGhosttyScript(ctx, ghosttyScriptEach, tabsLimit)
	}
	tabCache.Lock()
	defer tabCache.Unlock()
	tabCache.reading, tabCache.doneAt = false, time.Now()
	if ok {
		tabCache.tabs, tabCache.goodAt = parseGhosttyTabs(out), tabCache.doneAt
	}
}

// The key goes to the terminal of the tab the hub named, and only if that
// terminal is in the session's folder or shows the session's name in its
// title (a tab moved since the hub last looked must not get another
// session's interrupt; a terminal started with a command reports no folder). Ghostty delivers it to that
// terminal wherever the owner's focus is.
const ghosttyKeyScript = `on run argv
	set wid to item 1 of argv
	set n to (item 2 of argv) as integer
	set dir to item 3 of argv
	set k to item 4 of argv
	set nm to item 5 of argv
	if application "Ghostty" is not running then return "Ghostty is not running"
	tell application "Ghostty"
		repeat with w in windows
			if (id of w) is wid then
				if (count of tabs of w) < n then return "that tab is gone"
				set term to focused terminal of (tab n of w)
				if (working directory of term) is not dir and (nm is "" or (name of term) does not contain nm) then return "that tab has moved: look again"
				if k is "sendnow" then
					perform action "text:\\x18\\x13" on term
				else
					send key k to term
				end if
				return "ok"
			end if
		end repeat
	end tell
	return "that window is gone"
end run`

// Ghostty's own names for them (checked against Ghostty on 9-Dec-2026: it refuses "arrow_up", and a digit key
// sent this way types nothing).
//
// "sendnow" (ctrl+x ctrl+s) is not sent as keys: Claude Code turns on the kitty keyboard protocol in Ghostty, and
// there Ghostty's 'send key "x" modifiers "control"' puts nothing at all into the terminal (measured with a byte
// logger, 14-Dec-2026: the key arrives in a plain terminal and vanishes with the protocol on). Ghostty's "text:"
// action writes the two control bytes as they are, and Claude Code takes them as the chord.
var ghosttyKeys = map[string]string{"escape": "escape", "enter": "enter", "up": "arrowUp", "down": "arrowDown", "sendnow": "sendnow"}

// PressKey presses req.Key in the session's Ghostty terminal. It works only in
// the owner's desktop session (the app's, or a terminal's).
func PressKey(ctx context.Context, req desktopReq) error {
	k, ok := ghosttyKeys[req.Key]
	if !ok || !Keys[req.Key] {
		return errors.New("not a key walkie presses")
	}
	if req.Window == "" || req.Index < 1 {
		return errors.New("walkie does not know which terminal tab this session is in")
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "/usr/bin/osascript", "-e", ghosttyKeyScript, req.Window, strconv.Itoa(req.Index), req.Dir, k, req.Name).CombinedOutput()
	said := strings.TrimSpace(string(out))
	if err != nil {
		return errors.New("Ghostty: " + clipText(said, 200))
	}
	if said != "ok" {
		return errors.New(said)
	}
	return nil
}

// The same check as for a key, then the text goes in as a paste (so a line
// break in it is not an enter) and enter sends it.
const ghosttyTypeScript = `on run argv
	set wid to item 1 of argv
	set n to (item 2 of argv) as integer
	set dir to item 3 of argv
	set nm to item 4 of argv
	set msg to item 5 of argv
	if application "Ghostty" is not running then return "Ghostty is not running"
	tell application "Ghostty"
		repeat with w in windows
			if (id of w) is wid then
				if (count of tabs of w) < n then return "that tab is gone"
				set term to focused terminal of (tab n of w)
				if (working directory of term) is not dir and (nm is "" or (name of term) does not contain nm) then return "that tab has moved: look again"
				input text msg to term
				delay 0.25
				send key "enter" to term
				return "ok"
			end if
		end repeat
	end tell
	return "that window is gone"
end run`

// TypeText types req.Text into the session's Ghostty terminal and presses
// enter. It works only in the owner's desktop session.
func TypeText(ctx context.Context, req desktopReq) error {
	if req.Window == "" || req.Index < 1 {
		return errors.New("walkie does not know which terminal tab this session is in")
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "/usr/bin/osascript", "-e", ghosttyTypeScript, req.Window, strconv.Itoa(req.Index), req.Dir, req.Name, req.Text).CombinedOutput()
	said := strings.TrimSpace(string(out))
	if err != nil {
		return errors.New("Ghostty: " + clipText(said, 200))
	}
	if said != "ok" {
		return errors.New(said)
	}
	return nil
}

// localTabs reads Ghostty's tabs in this process (the app's read, for a check):
// it waits for the whole of one read.
func localTabs(ctx context.Context) ([]Tab, error) {
	return ghosttyTabs(ctx, tabsLimit+5*time.Second), nil
}
