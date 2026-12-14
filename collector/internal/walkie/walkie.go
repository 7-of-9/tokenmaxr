// Package walkie is `tokenmaxr walkie`: what the owner's walkie hub (a
// push-to-talk phone console for his Claude Code sessions, on another of his
// machines) may ask of this one, and nothing more.
//
// The hub's SSH key is limited to this command by its authorized_keys line:
//
//	restrict,from="<hub's addresses>",command="<path to tokenmaxr> walkie" ssh-ed25519 ... walkie-hub@...
//
// so it gets no shell, no files and no forwarding. It names one of three
// requests in SSH_ORIGINAL_COMMAND (run by hand, the arguments instead), all
// about this account's Claude Code sessions (and its open Antigravity agy
// conversations, drawn as sessions: agy.go):
//
//	board                   every 8 s, one JSON line: the live sessions, with
//	                        the end of each transcript that has grown
//	follow <sessionId> <n>  a session's transcript from byte n (-1: the last
//	                        400 KB), as it grows
//	send <name> <mode>      deliver the text on stdin to the live session
//	                        <name> (base64url), through Claude Code's own
//	                        cross-session messaging: a headless claude whose
//	                        only tool is SendMessage. <mode> is bypass or
//	                        default, the target's permission class (Claude
//	                        Code holds a message across classes for approval).
//	type <name> <window> <tab>
//	                        type the text on stdin into the terminal of the
//	                        live session <name> (base64url) and press enter,
//	                        as the owner would at it (a Mac's Ghostty tab,
//	                        named by the hub; on Windows its console).
//	                        If Claude Code was working and put the message in
//	                        its queue, its send-now chord (the key "sendnow")
//	                        is pressed too, so the message is taken at once.
//	put <ext>               keep the picture on stdin (base64; png, jpg, gif or
//	                        webp, checked by its first bytes) in tokenmaxr's
//	                        home and say its path, for a message that names
//	                        it. Pictures older than a week are removed.
//	key <name> <key> [<window> <tab>]
//	                        press one key in the terminal of the live session
//	                        <name> (base64url), as the owner would at it:
//	                        escape (Claude Code's interrupt), enter, up or
//	                        down (its prompts' choices), or sendnow (ctrl+x
//	                        ctrl+s: take what waits in its queue at once). On a Mac the hub
//	                        says which Ghostty window and tab it means.
package walkie

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
)

// Interval is how often board reports; Poll how often follow looks for more;
// Watch is how often board looks, between reports, for a session whose state
// changed (it reports at once then).
var (
	Interval = 8 * time.Second
	Poll     = 500 * time.Millisecond
	Watch    = time.Second
)

const (
	relayName   = "walkie"  // the relay session's name; never listed
	tailBytes   = 96 << 10  // the end of a transcript board sends
	backlog     = 400 << 10 // what follow -1 starts with
	chunk       = 1 << 20   // the most follow sends in one line
	maxMessage  = 20000     // characters
	marker      = "[walkie] "
	relayPrompt = `You are a delivery relay and nothing else.
Call the SendMessage tool exactly once, with "to" set to %q and "message" set to the text between the
BEGIN and END lines below, copied exactly, character for character, with nothing added, removed or reworded.
Do not do anything else. Afterwards reply with the single word: sent. If the call fails, reply with the error.
BEGIN
%s
END`
)

var (
	sessionID = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)
	offset    = regexp.MustCompile(`^-?\d{1,15}$`)
	plain     = regexp.MustCompile(`^[A-Za-z0-9 ,.?!]*`)
)

// registry is what Claude Code keeps in sessions/<pid>.json for a running session.
type registry struct {
	Pid       int    `json:"pid"`
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Kind      string `json:"kind"`
	Version   string `json:"version"`
	StartedAt int64  `json:"startedAt"`
	StatusAt  int64  `json:"statusUpdatedAt"`
	ProcStart string `json:"procStart"` // when its process started, as ps prints it in UTC
}

type entry struct {
	Pid       int     `json:"pid"`
	Name      string  `json:"name"`
	Status    string  `json:"status,omitempty"`
	Kind      string  `json:"kind,omitempty"`
	Cwd       string  `json:"cwd,omitempty"`
	SessionID string  `json:"sessionId"`
	Version   string  `json:"version,omitempty"`
	StartedAt int64   `json:"startedAt,omitempty"`
	StatusAt  int64   `json:"statusAt,omitempty"`
	Size      int64   `json:"size,omitempty"`
	MtimeMs   int64   `json:"mtimeMs,omitempty"`
	Tail      string  `json:"tail,omitempty"`
	Stopped   bool    `json:"stopped,omitempty"`   // suspended (Ctrl+Z): not what its tab shows
	Agents    []Agent `json:"agents,omitempty"`    // background agents still running
	Flows     []Flow  `json:"workflows,omitempty"` // workflows still running
	Shells    []Shell `json:"shells,omitempty"`    // commands it runs in shells of its own
}

// Main answers one request and returns the exit code.
func Main(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout io.Writer) int {
	words := strings.Fields(getenv("SSH_ORIGINAL_COMMAND"))
	if len(words) == 0 {
		words = args
	}
	w := &writer{enc: json.NewEncoder(stdout)}
	dir := claudeDir(getenv)
	verb := ""
	if len(words) > 0 {
		verb = words[0]
	}
	arg := func(i int) string {
		if i < len(words) {
			return words[i]
		}
		return ""
	}
	switch verb {
	case "board":
		return board(ctx, dir, w)
	case "follow":
		return follow(ctx, dir, arg(1), arg(2), w)
	case "send":
		return send(ctx, dir, getenv, arg(1), arg(2), stdin, w)
	case "type":
		return typeText(ctx, dir, arg(1), arg(2), arg(3), stdin, w)
	case "put":
		return put(arg(1), stdin, w)
	case "key":
		return key(ctx, dir, arg(1), arg(2), arg(3), arg(4), w)
	case "tabs": // what this desktop's terminal shows, read here (a check, run in the desktop session)
		tabs, err := localTabs(ctx)
		msg := map[string]any{"t": "tabs", "tabs": tabs}
		if err != nil {
			msg["error"] = err.Error()
		}
		w.say(msg)
		return 0
	}
	w.say(map[string]string{"t": "error", "text": "walkie: board, follow, send, type, put, key or tabs only"})
	return 2
}

type writer struct {
	enc *json.Encoder
	err error
}

// say writes one JSON line; once the hub has hung up it stops the request.
func (w *writer) say(v any) bool {
	if w.err == nil {
		w.err = w.enc.Encode(v)
	}
	return w.err == nil
}

func claudeDir(getenv func(string) string) string {
	if d := getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

// live lists the sessions whose process still runs (a session that died
// without tidying up leaves its file behind), never the relay's own.
func live(dir string) []registry {
	files, _ := filepath.Glob(filepath.Join(dir, "sessions", "*.json"))
	var out []registry
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var r registry
		if json.Unmarshal(b, &r) != nil || r.Pid <= 0 || r.SessionID == "" || r.Name == relayName {
			continue
		}
		if pidRunning(r.Pid) {
			out = append(out, r)
		}
	}
	return sameProcesses(out)
}

var notWord = regexp.MustCompile(`[^A-Za-z0-9]`)

// transcript finds the session's transcript: projects/<cwd, every other
// character a dash>/<sessionId>.jsonl, or wherever else it is.
func transcript(dir string, r registry) string {
	p := filepath.Join(dir, "projects", notWord.ReplaceAllString(r.Cwd, "-"), r.SessionID+".jsonl")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	hits, _ := filepath.Glob(filepath.Join(dir, "projects", "*", r.SessionID+".jsonl"))
	if len(hits) > 0 {
		return hits[0]
	}
	return ""
}

func readRange(path string, off, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	got, err := f.ReadAt(buf, off)
	if err != nil && err != io.EOF {
		return nil, err
	}
	return buf[:got], nil
}

func board(ctx context.Context, dir string, w *writer) int {
	seen := map[string]int64{}
	paths := map[string]string{}
	agy := &agyBoard{home: agyHome(os.Getenv)}
	for {
		list := []entry{}
		rs := live(dir)
		pids := make([]int, 0, len(rs))
		for _, r := range rs {
			pids = append(pids, r.Pid)
		}
		held := stopped(pids)
		shells := childShells(pids)
		for _, r := range rs {
			if paths[r.SessionID] == "" {
				paths[r.SessionID] = transcript(dir, r)
			}
			e := entry{Pid: r.Pid, Name: r.Name, Status: r.Status, Kind: r.Kind, Cwd: r.Cwd, SessionID: r.SessionID,
				Version: r.Version, StartedAt: r.StartedAt, StatusAt: r.StatusAt, Stopped: held[r.Pid], Shells: shells[r.Pid]}
			e.Agents, e.Flows = backgroundWork(paths[r.SessionID], r.StartedAt)
			if t := paths[r.SessionID]; t != "" {
				if st, err := os.Stat(t); err == nil {
					e.Size, e.MtimeMs = st.Size(), st.ModTime().UnixMilli()
					if seen[r.SessionID] != st.Size() {
						start := max(0, st.Size()-tailBytes)
						if b, err := readRange(t, start, st.Size()-start); err == nil {
							e.Tail = base64.StdEncoding.EncodeToString(b)
							seen[r.SessionID] = st.Size()
						}
					}
				}
			}
			list = append(list, e)
		}
		list = append(list, agy.entries()...) // Antigravity's open conversations, drawn as sessions
		msg := map[string]any{"t": "board", "sessions": list}
		var tr struct {
			Tabs []Tab `json:"tabs"`
		}
		if askDesktop(desktopReq{Op: "tabs"}, &tr, 6*time.Second) && len(tr.Tabs) > 0 {
			msg["tabs"] = tr.Tabs // the hub matches them to sessions: by pid where known, else by folder and title
		}
		if !w.say(msg) {
			return 0
		}
		// The next board is due in Interval, or at once when a session's state changes (it starts or ends a turn,
		// waits at a prompt, is renamed, begins or exits): the phone showed "Working…" and its esc key for up to
		// twelve seconds after a reply had ended (owner direction 14-Dec-2026: "re-assess all the UI/UX"). Looked for
		// every second; a change is reported a moment later, so the transcript's end is in the same board.
		was, step := boardSig(dir), min(Watch, Interval)
		for waited := time.Duration(0); waited < Interval; waited += step {
			select {
			case <-ctx.Done():
				return 0
			case <-time.After(step):
			}
			if boardSig(dir) != was {
				time.Sleep(step / 4)
				break
			}
		}
	}
}

// boardSig is the live sessions' states in one string: which sessions there
// are, what each is called and doing, and since when.
func boardSig(dir string) string {
	var b strings.Builder
	for _, r := range live(dir) {
		fmt.Fprintf(&b, "%d|%s|%s|%s|%d;", r.Pid, r.SessionID, r.Name, r.Status, r.StatusAt)
	}
	return b.String()
}

func follow(ctx context.Context, dir, sid, from string, w *writer) int {
	if !sessionID.MatchString(sid) || !offset.MatchString(from) {
		w.say(map[string]string{"t": "error", "text": "bad request"})
		return 2
	}
	t := ""
	for _, r := range live(dir) {
		if r.SessionID == sid {
			t = transcript(dir, r)
		}
	}
	if t == "" {
		if ok, code := agyFollow(ctx, agyHome(os.Getenv), sid, w); ok {
			return code
		}
	}
	st, err := os.Stat(t)
	if t == "" || err != nil {
		w.say(map[string]string{"t": "gone"})
		return 0
	}
	off, _ := strconv.ParseInt(from, 10, 64)
	if off < 0 || off > st.Size() {
		off = max(0, st.Size()-backlog)
	}
	quiet := 0
	for {
		st, err := os.Stat(t)
		if err != nil {
			w.say(map[string]string{"t": "gone"})
			return 0
		}
		switch size := st.Size(); {
		case size < off:
			w.say(map[string]string{"t": "reset"})
			return 0
		case size > off:
			b, err := readRange(t, off, min(size-off, chunk))
			if err != nil || len(b) == 0 {
				break
			}
			if !w.say(map[string]any{"t": "bytes", "o": off, "b": base64.StdEncoding.EncodeToString(b)}) {
				return 0
			}
			off += int64(len(b))
			quiet = 0
			continue
		}
		if quiet++; quiet >= 20 { // so a hub that hung up is noticed
			if !w.say(map[string]string{"t": "ping"}) {
				return 0
			}
			quiet = 0
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(Poll):
		}
	}
}

func send(ctx context.Context, dir string, getenv func(string) string, name64, mode string, stdin io.Reader, w *writer) int {
	nb, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(name64, "="))
	name := string(nb)
	if err != nil || name == "" {
		w.say(map[string]any{"ok": false, "said": "bad name"})
		return 2
	}
	if mode != "bypass" && mode != "default" {
		w.say(map[string]any{"ok": false, "said": "bad mode"})
		return 2
	}
	found := false
	for _, r := range live(dir) {
		if r.Name == name {
			found = true
			break
		}
	}
	if !found {
		w.say(map[string]any{"ok": false, "said": "no such session here"})
		return 0
	}
	raw, _ := io.ReadAll(io.LimitReader(stdin, 4*maxMessage))
	text := strings.TrimSpace(string(raw))
	if text == "" || len([]rune(text)) > maxMessage {
		w.say(map[string]any{"ok": false, "said": "empty or too long"})
		return 2
	}
	// A Mac's app relays for an SSH login, which can't use the login in the Keychain.
	var r Result
	if !askDesktop(desktopReq{Op: "send", Name: name, Mode: mode, Text: text}, &r, 3*time.Minute) {
		r = Relay(ctx, dir, name, mode, text)
	}
	w.say(r)
	return 0
}

// typeText types a message into a live session's terminal and presses enter
// (owner direction 9-Dec-2026, choosing it over the relay: it arrives at once,
// as his own prompt, and Claude Code queues it itself while it works). Never
// into a suspended session: the shell on top of it would run the words.
func typeText(ctx context.Context, dir, name64, window, index string, stdin io.Reader, w *writer) int {
	nb, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(name64, "="))
	name := string(nb)
	if err != nil || name == "" {
		w.say(map[string]any{"ok": false, "said": "bad name"})
		return 2
	}
	var target *registry
	for _, r := range live(dir) {
		if r.Name == name {
			target = &r
			break
		}
	}
	var agyR *agyRender
	if target == nil {
		if c := agyTarget(agyHome(os.Getenv), name); c != nil && c.Pid > 0 {
			target = &registry{Pid: c.Pid, Cwd: c.Cwd, Name: name}
			agyR = newAgyRender(*c)
			_, _ = agyR.update()
		}
	}
	if target == nil || stopped([]int{target.Pid})[target.Pid] {
		w.say(map[string]any{"ok": false, "said": "no such session here, or it is suspended"})
		return 0
	}
	raw, _ := io.ReadAll(io.LimitReader(stdin, 4*maxMessage))
	text := strings.TrimSpace(string(raw))
	if text == "" || len([]rune(text)) > maxMessage {
		w.say(map[string]any{"ok": false, "said": "empty or too long"})
		return 2
	}
	n, _ := strconv.Atoi(index)
	req := desktopReq{Op: "type", Name: name, Text: text, Window: window, Index: n, Pid: target.Pid, Dir: target.Cwd}
	path := ""
	var before int64
	if agyR != nil {
		before = int64(len(agyR.text()))
	} else {
		path = transcript(dir, *target)
		if st, err := os.Stat(path); err == nil {
			before = st.Size()
		}
	}
	var r Result
	defer func() {
		// Typed is not yet arrived (one message of six went nowhere on dragon-reborn, 9-Dec-2026): it has arrived
		// when the transcript shows it, as a prompt or in Claude Code's queue. Otherwise walkie says it can't confirm.
		if r.OK {
			if agyR != nil {
				r.Delivered = agyArrived(agyR, int(before), text)
			} else {
				r.Delivered, r.Queued = typedArrived(path, before, text)
				// Typed while Claude Code works, a message waits in its queue for the next step (a quarter of a minute
				// behind a running command, longer behind a long reply). His messages from walkie never wait (owner
				// direction 14-Dec-2026): Claude Code's send-now chord is pressed, and walkie says whether the queue
				// then gave the message up.
				if r.Queued {
					kr := desktopReq{Op: "key", Name: name, Key: "sendnow", Window: window, Index: n, Pid: target.Pid, Dir: target.Cwd}
					var pressed Result
					if !askDesktop(kr, &pressed, 15*time.Second) || !pressed.OK {
						// no app, or one from before this key: pressed from here where that can work (a terminal)
						if PressKey(ctx, kr) == nil {
							pressed.OK = true
						}
					}
					if pressed.OK {
						r.Now = queueTook(path, before, text)
					}
					if !r.Now {
						r.Said = "queued: Claude Code takes it at its next step"
					}
				}
			}
			if !r.Delivered {
				r.Said = "typed, but it has not shown in the session yet"
			}
		}
		w.say(r)
	}()
	if !askDesktop(req, &r, 20*time.Second) {
		if err := TypeText(ctx, req); err != nil {
			r = Result{Said: err.Error()}
			if runtime.GOOS == "windows" {
				r.Said = "the tokenmaxr app on that desktop did not answer (it types the text): is it running?"
			}
		} else {
			r = Result{OK: true, Delivered: true}
		}
	}
	return 0
}

// typedNeedle is the plain start of text to look for in a transcript ("" when
// it has none long enough to tell it by).
func typedNeedle(text string) string {
	needle := strings.TrimSpace(plain.FindString(text))
	if len(needle) > 40 {
		needle = needle[:40]
	}
	if len(needle) < 6 {
		return ""
	}
	return needle
}

// gained is what the transcript gained since from, by lines.
func gained(path string, from int64) []string {
	st, err := os.Stat(path)
	if err != nil || st.Size() <= from {
		return nil
	}
	b, err := readRange(path, from, min(st.Size()-from, 4<<20))
	if err != nil {
		return nil
	}
	return strings.Split(string(b), "\n")
}

func queueLine(l, op string) bool {
	return strings.Contains(l, `"type":"queue-operation"`) && strings.Contains(l, `"operation":"`+op+`"`)
}

// typedArrived looks for the start of text in what the transcript gained, for
// up to 5 s: arrived says it is there, queued that it is there as a message
// put in Claude Code's queue (typed while it worked) and not yet a prompt. A
// text with no plain start to look for counts as arrived, and as queued when
// the transcript gained a queued message at all.
func typedArrived(path string, from int64, text string) (arrived, queued bool) {
	if path == "" {
		return true, false
	}
	needle := typedNeedle(text)
	for i := 0; i < 25; i++ {
		for _, l := range gained(path, from) {
			if needle != "" && !strings.Contains(l, needle) {
				continue
			}
			if queueLine(l, "enqueue") {
				return true, true
			}
			if needle != "" {
				arrived = true // as a prompt, unless a queue line with it follows in this same read
			}
		}
		if arrived || (needle == "" && i >= 4) { // a text with nothing to look for: a second for a queue line to show
			return true, false
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false, false
}

var queueWait = 30 // looks, 200 ms apart

// queueTook waits up to 6 s for Claude Code's queue to give the message up
// after send-now: the transcript gains a queue line for it that is not its
// queueing, or the message as it was handed to the model.
func queueTook(path string, from int64, text string) bool {
	needle := typedNeedle(text)
	for i := 0; i < queueWait; i++ {
		for _, l := range gained(path, from) {
			if needle != "" && !strings.Contains(l, needle) {
				continue
			}
			if (strings.Contains(l, `"type":"queue-operation"`) && !queueLine(l, "enqueue")) || strings.Contains(l, `"queued_command"`) {
				return true
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

// put keeps a picture the owner pasted on his phone (owner direction
// 9-Dec-2026: "give me a way to paste screenshots") where the session can read
// it, and says the path. Only a picture: the bytes must start as one.
func put(ext string, stdin io.Reader, w *writer) int {
	const maxPicture = 12 << 20
	raw, _ := io.ReadAll(io.LimitReader(stdin, maxPicture*4/3+1024))
	b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(string(raw)), ""))
	kinds := map[string]string{"png": "\x89PNG", "jpg": "\xff\xd8\xff", "gif": "GIF8", "webp": "RIFF"}
	magic, known := kinds[ext]
	if err != nil || !known || len(b) < 16 || len(b) > maxPicture || !strings.HasPrefix(string(b[:8]), magic) {
		w.say(map[string]any{"ok": false, "said": "not a picture walkie takes (png, jpg, gif or webp, to 12 MB)"})
		return 2
	}
	home, err := paths.DefaultHome()
	if err != nil {
		w.say(map[string]any{"ok": false, "said": err.Error()})
		return 0
	}
	dir := filepath.Join(home, "walkie-pictures")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.say(map[string]any{"ok": false, "said": err.Error()})
		return 0
	}
	if old, err := os.ReadDir(dir); err == nil {
		for _, e := range old {
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 7*24*time.Hour {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	now := time.Now()
	p := filepath.Join(dir, fmt.Sprintf("phone-%s-%03d.%s", now.Format("20060102-150405"), now.Nanosecond()/1e6, ext))
	if err := os.WriteFile(p, b, 0o600); err != nil {
		w.say(map[string]any{"ok": false, "said": err.Error()})
		return 0
	}
	w.say(map[string]any{"ok": true, "path": p})
	return 0
}

// key presses one key in a live session's terminal (owner direction 9-Dec-2026:
// "i can't press esc on the phone to cancel the remote agent's work").
func key(ctx context.Context, dir, name64, k, window, index string, w *writer) int {
	nb, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(name64, "="))
	name := string(nb)
	if err != nil || name == "" || !Keys[k] {
		w.say(map[string]any{"ok": false, "said": "bad name or key"})
		return 2
	}
	var target *registry
	for _, r := range live(dir) {
		if r.Name == name {
			target = &r
			break
		}
	}
	if target == nil {
		if c := agyTarget(agyHome(os.Getenv), name); c != nil && c.Pid > 0 {
			target = &registry{Pid: c.Pid, Cwd: c.Cwd, Name: name}
		}
	}
	if target == nil {
		w.say(map[string]any{"ok": false, "said": "no such session here"})
		return 0
	}
	n, _ := strconv.Atoi(index)
	req := desktopReq{Op: "key", Name: name, Key: k, Window: window, Index: n, Pid: target.Pid, Dir: target.Cwd}
	var r Result
	if !askDesktop(req, &r, 15*time.Second) {
		if err := PressKey(ctx, req); err != nil {
			r = Result{Said: err.Error()}
			if runtime.GOOS == "windows" {
				r.Said = "the tokenmaxr app on that desktop did not answer (it presses the key): is it running?"
			}
		} else {
			r = Result{OK: true, Delivered: true}
		}
	}
	w.say(r)
	return 0
}

// Result is what a delivery came to.
type Result struct {
	OK        bool   `json:"ok"`
	Delivered bool   `json:"delivered"`
	Said      string `json:"said"`
	Queued    bool   `json:"queued,omitempty"` // typed while Claude Code worked: it went to its queue
	Now       bool   `json:"now,omitempty"`    // ... and send-now was pressed and the queue gave it up at once
}

// Relay delivers text to the live session named name through Claude Code's
// own cross-session messaging: a headless claude, on this account's login,
// whose only tool is SendMessage, in the target's permission class (mode).
func Relay(ctx context.Context, dir, name, mode, text string) Result {
	var target *registry
	for _, r := range live(dir) {
		if r.Name == name {
			target = &r
			break
		}
	}
	if target == nil || (mode != "bypass" && mode != "default") || text == "" {
		return Result{Said: "no such session here"}
	}
	body := marker + text
	relay := filepath.Join(os.TempDir(), "tokenmaxr-walkie")
	if home, err := paths.DefaultHome(); err == nil {
		relay = filepath.Join(home, "walkie-relay")
	}
	if err := os.MkdirAll(relay, 0o700); err != nil {
		return Result{Said: err.Error()}
	}
	flags := []string{"-p", "--name", relayName, "--model", "haiku", "--tools", "SendMessage", "--allowedTools", "SendMessage"}
	if mode == "bypass" {
		flags = append(flags, "--permission-mode", "bypassPermissions")
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cctx, claudePath(), flags...)
	cmd.Dir = relay
	cmd.Env = withoutVar(os.Environ(), "ANTHROPIC_API_KEY") // the machine's own Claude login
	cmd.Stdin = strings.NewReader(fmt.Sprintf(relayPrompt, name, body))
	out, _ := cmd.CombinedOutput()
	said := strings.TrimSpace(string(out))
	ok := regexp.MustCompile(`(?i)\bsent\b`).MatchString(said)
	if !ok && strings.Contains(said, "Not logged in") && runtime.GOOS == "darwin" {
		said = "claude is not logged in over SSH on a Mac (its login is in the Keychain): start the tokenmaxr app, which relays for walkie"
	}
	delivered := false
	if t := transcript(dir, *target); ok && t != "" {
		needle := marker + plain.FindString(text)
		if len(needle) > len(marker)+40 {
			needle = needle[:len(marker)+40]
		}
		for i := 0; i < 8 && !delivered; i++ {
			if st, err := os.Stat(t); err == nil {
				start := max(0, st.Size()-64<<10)
				if b, err := readRange(t, start, st.Size()-start); err == nil && strings.Contains(string(b), needle) {
					delivered = true
					break
				}
			}
			time.Sleep(600 * time.Millisecond)
		}
	}
	if len(said) > 400 {
		said = said[:400]
	}
	return Result{OK: ok, Delivered: delivered, Said: said}
}

func claudePath() string {
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".local", "bin", "claude")
	if runtime.GOOS == "windows" {
		p += ".exe"
	}
	if _, err := os.Stat(p); err == nil {
		return p
	}
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	return p
}

func withoutVar(env []string, name string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(strings.ToUpper(kv), strings.ToUpper(name)+"=") {
			out = append(out, kv)
		}
	}
	return out
}
