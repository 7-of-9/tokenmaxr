//go:build darwin

package walkie

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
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

type desktopReq struct {
	Op   string `json:"op"` // send | tabs
	Name string `json:"name,omitempty"`
	Mode string `json:"mode,omitempty"`
	Text string `json:"text,omitempty"`
}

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
	case "tabs":
		out = map[string]any{"tabs": ghosttyTabs(ctx)}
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

// Tab is a terminal tab: the name it shows (the owner's, if he named it), its
// terminal's own title (what Claude Code set) and its folder.
type Tab struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Dir   string `json:"dir"`
}

var tabCache struct {
	sync.Mutex
	at   time.Time
	tabs []Tab
}

// Ghostty's scripting dictionary: windows > tabs (name) > focused terminal
// (name, working directory). Not asked while Ghostty isn't running (a "tell"
// would start it). Fields are split by the unit separator, rows by line feeds.
const ghosttyScript = `if application "Ghostty" is not running then return ""
set out to ""
set sep to (character id 31)
tell application "Ghostty"
	repeat with w in windows
		repeat with t in tabs of w
			set term to focused terminal of t
			set out to out & (name of t) & sep & (name of term) & sep & (working directory of term) & linefeed
		end repeat
	end repeat
end tell
return out`

func ghosttyTabs(ctx context.Context) []Tab {
	tabCache.Lock()
	defer tabCache.Unlock()
	if time.Since(tabCache.at) < 5*time.Second {
		return tabCache.tabs
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "/usr/bin/osascript", "-e", ghosttyScript).Output()
	tabs := []Tab{}
	if err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			f := strings.Split(line, "\x1f")
			if len(f) == 3 {
				tabs = append(tabs, Tab{Name: f[0], Title: f[1], Dir: f[2]})
			}
		}
	}
	tabCache.at, tabCache.tabs = time.Now(), tabs
	return tabs
}
