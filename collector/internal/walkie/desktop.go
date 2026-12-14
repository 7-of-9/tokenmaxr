package walkie

import (
	"sort"
	"strings"
)

// The owner's terminal tabs, as his desktop shows them, so walkie can show the
// same tabs, in the same order, under the same names (owner direction
// 8-Dec-2026: "faithful reproductions of how they appear on the source
// machines"). Read by the tokenmaxr app in his desktop session: Ghostty's on a
// Mac (desktop_darwin.go), Windows Terminal's on Windows (desktop_windows.go).

type desktopReq struct {
	Op     string `json:"op"` // send | tabs | key | type
	Name   string `json:"name,omitempty"`
	Mode   string `json:"mode,omitempty"`
	Text   string `json:"text,omitempty"`
	Key    string `json:"key,omitempty"`    // key: one of Keys
	Window string `json:"window,omitempty"` // key, Ghostty: the tab's window
	Index  int    `json:"index,omitempty"`  // key, Ghostty: the tab's place in it
	Pid    int    `json:"pid,omitempty"`    // key: the session's process
	Dir    string `json:"dir,omitempty"`    // key: the session's folder
}

// Keys are the keys walkie may press in a session's terminal: Claude Code's
// interrupt, what moves through and answers its prompts, and "sendnow":
// Claude Code's send-now chord, ctrl+x ctrl+s, which makes it take the messages
// waiting in its queue at once instead of at its next step (owner direction
// 14-Dec-2026: "always ensure that my walkie msgs are ALWAYS made current
// immediately"). Nothing that types text.
//
// The chord, not ctrl+enter: Claude Code binds send-now to both and shows
// whichever the terminal can tell apart ("ctrl+enter to send now" in Ghostty,
// "ctrl+x ctrl+s to send now" elsewhere), and the chord is two plain control
// bytes that every terminal passes. Checked on Claude Code 2.1.332, 2.1.334 and
// 2.1.346 (14-Dec-2026): with a message queued behind a running command, the
// command goes on in the background and the message is answered within 2 s;
// while a reply is being written the reply is cut where it was; with nothing
// queued the chord does nothing.
var Keys = map[string]bool{"escape": true, "enter": true, "up": true, "down": true, "sendnow": true}

// Tab is one terminal tab.
type Tab struct {
	Term     string `json:"term"`            // ghostty | wt
	Window   string `json:"window"`          // its window; a window's tabs come left to right
	Index    int    `json:"index"`           // its place in that window, from 1
	Name     string `json:"name"`            // what the tab shows (the owner's name for it, if he named it)
	Title    string `json:"title,omitempty"` // its terminal's own title, what Claude Code set (Ghostty)
	Dir      string `json:"dir,omitempty"`   // its folder (Ghostty)
	Selected bool   `json:"selected,omitempty"`
	Pid      int    `json:"pid,omitempty"`   // the Claude Code process in it, when known (Windows)
	Shell    string `json:"shell,omitempty"` // powershell | pwsh | cmd | … (Windows: its icon)
}

// uiaWindow is a Windows Terminal window as UI Automation reads it.
type uiaWindow struct {
	Hwnd int64    `json:"hwnd"`
	Tabs []uiaTab `json:"tabs"`
}

type uiaTab struct {
	Name     string `json:"name"`
	Selected bool   `json:"selected"`
	Icon     bool   `json:"icon"` // a terminal tab shows its profile's icon; the Settings tab has none
}

// conShell is a shell Windows Terminal started, with the window its hidden
// console window belongs to.
type conShell struct {
	Pid     int
	Owner   int64 // the Windows Terminal window
	Created int64 // when it started (100 ns)
	Exe     string
}

// wtTabs ties Windows Terminal's tabs to the Claude Code sessions in them.
// Windows Terminal says nothing of which process a tab holds, but each shell's
// hidden console window is owned by the window its tab is in, and within a
// window the shells started in the order their tabs stand (new tabs open at the
// end; a restored window opens its tabs in order). So when a window has as many
// terminal tabs as shells, the nth tab holds the nth shell to start, and the
// session whose process descends from that shell. Otherwise (a split pane, a tab
// dragged into a new order) the tab carries no pid and the hub goes by titles.
// parent maps each process to its parent; sessions are the live sessions' pids.
func wtTabs(wins []uiaWindow, shells []conShell, parent map[int]int, sessions []int) []Tab {
	inShell := map[int]int{} // shell pid -> session pid
	isShell := map[int]bool{}
	for _, s := range shells {
		isShell[s.Pid] = true
	}
	for _, p := range sessions {
		for q, n := parent[p], 0; q > 0 && n < 12; q, n = parent[q], n+1 {
			if isShell[q] {
				inShell[q] = p
				break
			}
		}
	}
	out := []Tab{}
	for _, w := range wins {
		var mine []conShell
		for _, s := range shells {
			if s.Owner == w.Hwnd {
				mine = append(mine, s)
			}
		}
		sort.SliceStable(mine, func(i, j int) bool { return mine[i].Created < mine[j].Created })
		terms := []uiaTab{}
		for _, t := range w.Tabs {
			if t.Icon || len(w.Tabs) == 1 || !strings.EqualFold(t.Name, "Settings") {
				terms = append(terms, t)
			}
		}
		paired := len(terms) == len(mine)
		for i, t := range terms {
			tab := Tab{Term: "wt", Window: itoa64(w.Hwnd), Index: i + 1, Name: t.Name, Selected: t.Selected}
			if paired {
				tab.Pid = inShell[mine[i].Pid]
				tab.Shell = strings.TrimSuffix(strings.ToLower(mine[i].Exe), ".exe")
			}
			out = append(out, tab)
		}
	}
	return out
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
