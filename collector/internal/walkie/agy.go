package walkie

// Antigravity's CLI (agy) sessions, shown in walkie beside Claude Code's (owner direction 14-Dec-2026: "Where's my
// antigravity tab?", then "1": walkie shows them, with what they say and do, and takes what he types).
//
// agy keeps, under ~/.gemini/antigravity-cli:
//
//	presence/<conversation>.lock         held (locked) by the agy process while that conversation is open
//	conversations/<conversation>.db      SQLite: table steps, one row per step, its payload a protobuf
//	cache/conversation_metadata.json     each conversation's title and workspace folder
//
// Walkie's hub reads Claude Code transcripts, so tokenmaxr turns agy's steps into Claude Code's transcript lines (a
// prompt, a reply, a tool call and its answer) and serves them as a session's transcript: kind "agy", the
// conversation's id as its session id. Nothing is written anywhere; agy's database is opened read-only.
//
// The steps' payloads have no published schema. The fields used, read from agy's own databases (14-Dec-2026):
//
//	1                       step type: 14 his prompt, 15 agy's reply, 132 a tool call (others are not drawn)
//	5.4.1, 5.4.2, 5.4.3     a tool call's id, tool name and arguments (JSON)
//	19.2                    his prompt's text
//	20.1                    the reply's text (markdown)
//	140.2.1                 the tool's answer as text
//
// and the row's status: 2 running, 3 or 5 done (5: older steps), 6 failed, 7 cancelled.

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // agy keeps each conversation in SQLite
)

// agyConv is one open agy conversation.
type agyConv struct {
	ID      string
	Title   string
	Cwd     string
	Pid     int   // the agy process holding it, when known (Windows)
	OpenAt  int64 // when it was opened (ms), from its presence lock
	Bypass  bool  // started with --dangerously-skip-permissions
	dbPath  string
	shellOf string
}

var agyID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func agyHome(getenv func(string) string) string {
	if d := getenv("AGY_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

// agyLive lists the conversations an agy process has open: those whose presence lock is held.
func agyLive(home string) []agyConv {
	locks, _ := filepath.Glob(filepath.Join(home, "presence", "*.lock"))
	var out []agyConv
	for _, l := range locks {
		id := strings.TrimSuffix(filepath.Base(l), ".lock")
		if !agyID.MatchString(id) || !lockHeld(l) {
			continue
		}
		db := filepath.Join(home, "conversations", id+".db")
		if _, err := os.Stat(db); err != nil {
			continue
		}
		c := agyConv{ID: id, dbPath: db}
		if st, err := os.Stat(l); err == nil {
			c.OpenAt = st.ModTime().UnixMilli()
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil
	}
	var meta struct {
		Conversations map[string]struct {
			Summary struct {
				Title         string   `json:"Title"`
				Preview       string   `json:"Preview"`
				WorkspaceURIs []string `json:"WorkspaceURIs"`
			} `json:"summary"`
		} `json:"conversations"`
	}
	if b, err := os.ReadFile(filepath.Join(home, "cache", "conversation_metadata.json")); err == nil {
		_ = json.Unmarshal(b, &meta)
	}
	for i := range out {
		s := meta.Conversations[out[i].ID].Summary
		out[i].Title = strings.TrimSpace(s.Title)
		if out[i].Title == "" {
			out[i].Title = clipText(strings.TrimSpace(s.Preview), 60)
		}
		if out[i].Title == "" {
			out[i].Title = out[i].ID[:8]
		}
		if len(s.WorkspaceURIs) > 0 {
			if u, err := url.Parse(s.WorkspaceURIs[0]); err == nil && u.Scheme == "file" {
				p := u.Path
				if len(p) > 2 && p[0] == '/' && p[2] == ':' { // /C:/Users/... on Windows
					p = p[1:]
				}
				out[i].Cwd = filepath.FromSlash(p)
			}
		}
	}
	// Each conversation's process: the agy process that started nearest the moment its lock was taken.
	procs := agyProcesses()
	used := map[int]bool{}
	sort.Slice(out, func(i, j int) bool { return out[i].OpenAt > out[j].OpenAt })
	for i := range out {
		best, gap := 0, int64(1<<62)
		for _, p := range procs {
			if used[p.Pid] {
				continue
			}
			d := p.StartMs - out[i].OpenAt
			if d < 0 {
				d = -d
			}
			if d < gap {
				best, gap = p.Pid, d
			}
		}
		if best != 0 {
			used[best] = true
			out[i].Pid = best
			out[i].Bypass = strings.Contains(commandLine(best), "--dangerously-skip-permissions")
		}
	}
	return out
}

// agyName is the conversation's name in walkie: unique on the machine, never a Claude Code session's.
func agyName(c agyConv) string { return "agy · " + c.Title }

// ---- the steps, as Claude Code transcript lines ----------------------------------------------------------------

type agyStep struct {
	Idx     int64
	Type    int64
	Status  int64
	Payload []byte
}

func agyFinal(status int64) bool { return status == 3 || status == 5 || status == 6 || status == 7 }

// agyRender holds one conversation's lines as they have been read, so each look reads only what changed.
type agyRender struct {
	mu      sync.Mutex
	conv    agyConv
	buf     bytes.Buffer
	next    int64          // the first step not read yet
	pending map[int64]bool // tool calls drawn without their answer yet
	last    agyStep        // the newest step (its type and status say whether agy is working)
	at      int64          // when the newest step was written (ms)
}

func newAgyRender(c agyConv) *agyRender { return &agyRender{conv: c, pending: map[int64]bool{}} }

func openAgyDB(path string) (*sql.DB, error) {
	u := url.URL{Path: filepath.ToSlash(path)}
	p := u.EscapedPath()
	if len(p) > 1 && p[1] == ':' { // C:/... must be /C:/... in a file: address
		p = "/" + p
	}
	db, err := sql.Open("sqlite", "file:"+p+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(2000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// update reads the steps added since the last look and the answers of calls that were still running, and appends
// their lines. It returns whether anything was added.
func (r *agyRender) update() (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	db, err := openAgyDB(r.conv.dbPath)
	if err != nil {
		return false, err
	}
	defer db.Close()
	before := r.buf.Len()
	read := func(q string, args ...any) ([]agyStep, error) {
		rows, err := db.Query(q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []agyStep
		for rows.Next() {
			var s agyStep
			if err := rows.Scan(&s.Idx, &s.Type, &s.Status, &s.Payload); err != nil {
				return nil, err
			}
			out = append(out, s)
		}
		return out, rows.Err()
	}
	if len(r.pending) > 0 {
		var ids []string
		for i := range r.pending {
			ids = append(ids, fmt.Sprint(i))
		}
		done, err := read("select idx, step_type, status, step_payload from steps where idx in (" + strings.Join(ids, ",") + ") order by idx")
		if err != nil {
			return false, err
		}
		for _, s := range done {
			if agyFinal(s.Status) {
				r.answer(s)
				delete(r.pending, s.Idx)
			}
		}
	}
	steps, err := read("select idx, step_type, status, step_payload from steps where idx >= ? order by idx", r.next)
	if err != nil {
		return false, err
	}
	for _, s := range steps {
		r.draw(s)
		r.next = s.Idx + 1
	}
	var newest agyStep
	if err := db.QueryRow("select idx, step_type, status from steps order by idx desc limit 1").Scan(&newest.Idx, &newest.Type, &newest.Status); err == nil {
		r.last = newest
	}
	if st, err := os.Stat(r.conv.dbPath); err == nil {
		r.at = st.ModTime().UnixMilli()
	}
	return r.buf.Len() > before, nil
}

func (r *agyRender) line(v map[string]any) {
	if r.conv.Cwd != "" {
		v["cwd"] = r.conv.Cwd
	}
	if r.conv.Bypass {
		v["permissionMode"] = "bypassPermissions"
	}
	b, _ := json.Marshal(v)
	r.buf.Write(b)
	r.buf.WriteByte('\n')
}

func stepTime(p []byte) string {
	if t := pbGet(p, 5, 1, 1); t != nil {
		if sec, ok := pbVarint(t); ok && sec > 0 {
			return time.Unix(int64(sec), 0).UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func (r *agyRender) draw(s agyStep) {
	id := fmt.Sprintf("agy-%s-%d", r.conv.ID[:8], s.Idx)
	ts := stepTime(s.Payload)
	switch s.Type {
	case 14: // his prompt
		text := strings.TrimSpace(pbString(s.Payload, 19, 2))
		if text == "" {
			return
		}
		r.line(map[string]any{"type": "user", "uuid": id, "timestamp": ts, "message": map[string]any{"role": "user", "content": text}})
	case 15: // agy's reply
		text := strings.TrimSpace(pbString(s.Payload, 20, 1))
		if text == "" {
			return
		}
		r.line(map[string]any{"type": "assistant", "uuid": id, "timestamp": ts,
			"message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": text}}}})
	case 132: // a tool call, and its answer once it has one
		call := pbString(s.Payload, 5, 4, 1)
		if call == "" {
			call = id
		}
		name, input := agyTool(pbString(s.Payload, 5, 4, 2), pbString(s.Payload, 5, 4, 3))
		r.line(map[string]any{"type": "assistant", "uuid": id, "timestamp": ts,
			"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": call, "name": name, "input": input}}}})
		if agyFinal(s.Status) {
			r.answer(s)
		} else {
			r.pending[s.Idx] = true
		}
	}
}

// answer draws a finished tool call's answer.
func (r *agyRender) answer(s agyStep) {
	call := pbString(s.Payload, 5, 4, 1)
	if call == "" {
		call = fmt.Sprintf("agy-%s-%d", r.conv.ID[:8], s.Idx)
	}
	tool := pbString(s.Payload, 5, 4, 2)
	text := strings.TrimSpace(pbString(s.Payload, 140, 2, 1))
	isErr := s.Status == 6
	var result map[string]any
	switch {
	case s.Status == 7:
		text, result = "Cancelled", map[string]any{"walkieText": "Cancelled"}
	case tool == "run_command":
		out := text
		if i := strings.Index(out, "Command output:\n"); i >= 0 {
			out = out[i+len("Command output:\n"):]
		}
		if m := exitCode.FindStringSubmatch(text); m != nil && m[1] != "0" {
			isErr = true
			out = strings.TrimSpace(out + "\nexit code " + m[1])
		}
		result = map[string]any{"stdout": out}
	case tool == "update_steps":
		result = map[string]any{} // the plan is drawn with the call, as Claude Code's todos are
	case text == "" && s.Status == 5:
		return // an older step, kept without its answer
	default:
		result = map[string]any{"walkieText": agyLines(text, 3)}
	}
	if text == "" {
		text = "Done"
	}
	r.line(map[string]any{"type": "user", "uuid": fmt.Sprintf("agy-%s-%d-r", r.conv.ID[:8], s.Idx), "timestamp": stepTime(s.Payload),
		"toolUseResult": result,
		"message":       map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": call, "content": clipText(text, 4000), "is_error": isErr}}}})
}

var exitCode = regexp.MustCompile(`^Command exited with code (-?\d+)`)

func agyLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}

// agyTool names an agy tool call as Claude Code's nearest tool, so walkie draws it as Claude Code draws that one.
func agyTool(name, args string) (string, map[string]any) {
	var a map[string]any
	_ = json.Unmarshal([]byte(args), &a)
	if a == nil {
		a = map[string]any{}
	}
	s := func(k string) string { v, _ := a[k].(string); return v }
	switch name {
	case "run_command":
		shell := "Bash"
		if os.PathSeparator == '\\' {
			shell = "PowerShell"
		}
		return shell, map[string]any{"command": s("CommandLine"), "description": s("toolSummary")}
	case "read_file":
		return "Read", map[string]any{"file_path": s("Path")}
	case "edit_file":
		return "Edit", map[string]any{"file_path": s("Path")}
	case "write_file":
		return "Write", map[string]any{"file_path": s("Path")}
	case "search_web":
		return "WebSearch", map[string]any{"query": s("Query")}
	case "update_steps":
		var todos []any
		if steps, ok := a["steps"].([]any); ok {
			for _, x := range steps {
				m, _ := x.(map[string]any)
				st, _ := m["status"].(string)
				switch st {
				case "done":
					st = "completed"
				case "in_progress", "doing", "active":
					st = "in_progress"
				default:
					st = "pending"
				}
				title, _ := m["title"].(string)
				todos = append(todos, map[string]any{"content": title, "status": st})
			}
		}
		return "TodoWrite", map[string]any{"todos": todos}
	}
	return name, a
}

// text is everything drawn so far; size its length.
func (r *agyRender) text() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]byte(nil), r.buf.Bytes()...)
}

// status is where agy is: working while its newest step runs or his prompt waits for an answer.
func (r *agyRender) status() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last.Idx == 0 && r.last.Type == 0 {
		return "idle"
	}
	if !agyFinal(r.last.Status) || r.last.Type == 14 {
		return "busy"
	}
	return "idle"
}

// ---- protobuf, just enough to read fields by number --------------------------------------------------------

func pbVarint(b []byte) (uint64, bool) {
	var v uint64
	for i, s := 0, uint(0); i < len(b) && i < 10; i, s = i+1, s+7 {
		v |= uint64(b[i]&0x7f) << s
		if b[i] < 0x80 {
			return v, true
		}
	}
	return 0, false
}

// pbField returns the first field f of message b: its raw bytes (a length-delimited field's contents, or a
// varint's bytes).
func pbField(b []byte, f uint64) []byte {
	for i := 0; i < len(b); {
		k, n := uvarint(b[i:])
		if n <= 0 {
			return nil
		}
		i += n
		num, wire := k>>3, k&7
		var val []byte
		switch wire {
		case 0:
			_, m := uvarint(b[i:])
			if m <= 0 {
				return nil
			}
			val = b[i : i+m]
			i += m
		case 1:
			if i+8 > len(b) {
				return nil
			}
			val = b[i : i+8]
			i += 8
		case 5:
			if i+4 > len(b) {
				return nil
			}
			val = b[i : i+4]
			i += 4
		case 2:
			l, m := uvarint(b[i:])
			if m <= 0 || i+m+int(l) > len(b) || l > uint64(len(b)) {
				return nil
			}
			i += m
			val = b[i : i+int(l)]
			i += int(l)
		default:
			return nil
		}
		if num == f {
			return val
		}
	}
	return nil
}

func uvarint(b []byte) (uint64, int) {
	var v uint64
	for i, s := 0, uint(0); i < len(b) && i < 10; i, s = i+1, s+7 {
		v |= uint64(b[i]&0x7f) << s
		if b[i] < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

func pbGet(b []byte, path ...uint64) []byte {
	for _, f := range path {
		if b == nil {
			return nil
		}
		b = pbField(b, f)
	}
	return b
}

func pbString(b []byte, path ...uint64) string { return string(pbGet(b, path...)) }

// ---- the requests ------------------------------------------------------------------------------------------------

// agyBoard keeps one render per open conversation for the board's life.
type agyBoard struct {
	home    string
	renders map[string]*agyRender
	seen    map[string]int
}

func (a *agyBoard) entries() []entry {
	if a.renders == nil {
		a.renders, a.seen = map[string]*agyRender{}, map[string]int{}
	}
	var out []entry
	live := map[string]bool{}
	for _, c := range agyLive(a.home) {
		live[c.ID] = true
		r := a.renders[c.ID]
		if r == nil {
			r = newAgyRender(c)
			a.renders[c.ID] = r
		}
		r.conv.Title, r.conv.Cwd, r.conv.Pid, r.conv.Bypass = c.Title, c.Cwd, c.Pid, c.Bypass
		if _, err := r.update(); err != nil {
			continue
		}
		t := r.text()
		e := entry{Pid: c.Pid, Name: agyName(c), Status: r.status(), Kind: "agy", Cwd: c.Cwd, SessionID: c.ID,
			StartedAt: c.OpenAt, StatusAt: r.at, Size: int64(len(t)), MtimeMs: r.at}
		if a.seen[c.ID] != len(t) {
			start := max(0, len(t)-tailBytes)
			tail := append(t[start:], []byte(`{"type":"ai-title","aiTitle":`+jsonString(c.Title)+"}\n")...)
			e.Tail = b64(tail)
			a.seen[c.ID] = len(t)
		}
		out = append(out, e)
	}
	for id := range a.renders {
		if !live[id] {
			delete(a.renders, id)
			delete(a.seen, id)
		}
	}
	return out
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

// agyFollow streams one conversation's lines: the last backlog bytes of what is there (from a line's start), then
// what is added. The offset the hub asks for is not used: the lines are made here, not read from a file.
func agyFollow(ctx contextDone, home, id string, w *writer) (bool, int) {
	var conv *agyConv
	for _, c := range agyLive(home) {
		if c.ID == id {
			conv = &c
			break
		}
	}
	if conv == nil {
		return false, 0
	}
	r := newAgyRender(*conv)
	if _, err := r.update(); err != nil {
		w.say(map[string]string{"t": "error", "text": "agy: " + err.Error()})
		return true, 0
	}
	t := r.text()
	start := 0
	if len(t) > backlog {
		start = len(t) - backlog
		if i := bytes.IndexByte(t[start:], '\n'); i >= 0 {
			start += i + 1
		}
	}
	off := len(t)
	if !w.say(map[string]any{"t": "bytes", "o": start, "b": b64(t[start:])}) {
		return true, 0
	}
	quiet := 0
	for {
		select {
		case <-ctx.Done():
			return true, 0
		case <-time.After(Poll * 2):
		}
		if !lockHeld(filepath.Join(home, "presence", id+".lock")) {
			w.say(map[string]string{"t": "gone"})
			return true, 0
		}
		if added, err := r.update(); err == nil && added {
			t = r.text()
			if !w.say(map[string]any{"t": "bytes", "o": off, "b": b64(t[off:])}) {
				return true, 0
			}
			off = len(t)
			quiet = 0
			continue
		}
		if quiet++; quiet >= 10 {
			if !w.say(map[string]string{"t": "ping"}) {
				return true, 0
			}
			quiet = 0
		}
	}
}

type contextDone interface{ Done() <-chan struct{} }

// agyTarget finds the open conversation named name, for typing to it or pressing a key in it.
func agyTarget(home, name string) *agyConv {
	for _, c := range agyLive(home) {
		if agyName(c) == name {
			return &c
		}
	}
	return nil
}

// agyArrived waits up to 5 s for his text to show as a new prompt in the conversation, in what r draws after
// before (r was read just before the text was typed).
func agyArrived(r *agyRender, before int, text string) bool {
	needle := strings.TrimSpace(plain.FindString(text))
	if len(needle) > 40 {
		needle = needle[:40]
	}
	if needle == "" {
		return true
	}
	want := []byte(strings.Trim(jsonString(needle), `"`))
	for t0 := time.Now(); time.Since(t0) < 5*time.Second; time.Sleep(400 * time.Millisecond) {
		if _, err := r.update(); err != nil {
			continue
		}
		if b := r.text(); len(b) > before && bytes.Contains(b[before:], want) {
			return true
		}
	}
	return false
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
