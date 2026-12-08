package walkie

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Every session, name and transcript here is invented.

const sid = "0b773a4a-b65c-4eb0-908d-617bd96100a2"

// fakeClaude makes a Claude config directory with one live session (this
// test's own process) and one whose process is gone.
func fakeClaude(t *testing.T) (dir, transcriptPath string) {
	t.Helper()
	dir = t.TempDir()
	cwd := filepath.Join(dir, "work", "demo.app")
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reg := func(pid int, id, name string) string {
		b, _ := json.Marshal(map[string]any{"pid": pid, "sessionId": id, "cwd": cwd, "name": name, "status": "idle", "kind": "interactive"})
		return string(b)
	}
	write(filepath.Join(dir, "sessions", strconv.Itoa(os.Getpid())+".json"), reg(os.Getpid(), sid, "demo-app-1a"))
	write(filepath.Join(dir, "sessions", "2147480000.json"), reg(2147480000, "11111111-2222-3333-4444-555555555555", "gone-2b"))
	write(filepath.Join(dir, "sessions", "1.json.tmp"), "not a registry")
	transcriptPath = filepath.Join(dir, "projects", notWord.ReplaceAllString(cwd, "-"), sid+".jsonl")
	write(transcriptPath, `{"type":"ai-title","aiTitle":"Demo"}`+"\n"+`{"type":"last-prompt","lastPrompt":"hello"}`+"\n")
	return dir, transcriptPath
}

func env(dir, request string) func(string) string {
	return func(k string) string {
		switch k {
		case "CLAUDE_CONFIG_DIR":
			return dir
		case "SSH_ORIGINAL_COMMAND":
			return request
		}
		return ""
	}
}

// firstLines runs a request and returns its first n JSON lines.
func firstLines(t *testing.T, dir, request string, n int) []map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, w := io.Pipe()
	done := make(chan int, 1)
	go func() { done <- Main(ctx, nil, env(dir, request), strings.NewReader(""), w); w.Close() }()
	var out []map[string]any
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 4<<20), 4<<20)
	for len(out) < n && sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("not JSON: %q", sc.Text())
		}
		out = append(out, m)
	}
	cancel()
	r.Close() // the hub hangs up
	<-done
	return out
}

func TestBoardListsLiveSessionsOnly(t *testing.T) {
	dir, tp := fakeClaude(t)
	lines := firstLines(t, dir, "board", 1)
	if len(lines) != 1 || lines[0]["t"] != "board" {
		t.Fatalf("lines: %v", lines)
	}
	list := lines[0]["sessions"].([]any)
	if len(list) != 1 {
		t.Fatalf("want only the live session, got %v", list)
	}
	s := list[0].(map[string]any)
	if s["name"] != "demo-app-1a" || s["sessionId"] != sid {
		t.Fatalf("session: %v", s)
	}
	tail, _ := base64.StdEncoding.DecodeString(s["tail"].(string))
	want, _ := os.ReadFile(tp)
	if string(tail) != string(want) {
		t.Fatalf("tail %q, want %q", tail, want)
	}
}

func TestFollowStreamsTheTranscript(t *testing.T) {
	dir, tp := fakeClaude(t)
	Poll = 20 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, w := io.Pipe()
	go func() { Main(ctx, nil, env(dir, "follow "+sid+" -1"), strings.NewReader(""), w); w.Close() }()
	sc := bufio.NewScanner(r)
	next := func() map[string]any {
		t.Helper()
		if !sc.Scan() {
			t.Fatal("stream ended")
		}
		var m map[string]any
		json.Unmarshal(sc.Bytes(), &m)
		return m
	}
	first := next()
	b, _ := base64.StdEncoding.DecodeString(first["b"].(string))
	if first["t"] != "bytes" || first["o"].(float64) != 0 || !strings.Contains(string(b), "ai-title") {
		t.Fatalf("first: %v", first)
	}
	f, _ := os.OpenFile(tp, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"user"}` + "\n")
	f.Close()
	for {
		m := next()
		if m["t"] == "ping" {
			continue
		}
		b, _ := base64.StdEncoding.DecodeString(m["b"].(string))
		if string(b) != `{"type":"user"}`+"\n" {
			t.Fatalf("appended: %v %q", m, b)
		}
		break
	}
	r.Close()
}

func TestRefusesEverythingElse(t *testing.T) {
	dir, _ := fakeClaude(t)
	name := base64.RawURLEncoding.EncodeToString([]byte("demo-app-1a"))
	for _, tc := range []struct{ request, field, want string }{
		{"", "t", "error"},
		{"rm -rf /", "t", "error"},
		{"board; whoami", "t", "error"},
		{"follow ../../etc/passwd 0", "t", "error"},
		{"follow " + sid + " 12abc", "t", "error"},
		{"follow 99999999-9999-9999-9999-999999999999 0", "t", "gone"},
		{"send " + name + " sudo", "said", "bad mode"},
		{"send !!! bypass", "said", "bad name"},
		{"send " + base64.RawURLEncoding.EncodeToString([]byte("nobody")) + " bypass", "said", "no such session here"},
	} {
		lines := firstLines(t, dir, tc.request, 1)
		if len(lines) != 1 || lines[0][tc.field] != tc.want {
			t.Errorf("%q: got %v, want %s=%s", tc.request, lines, tc.field, tc.want)
		}
	}
}

func TestArgsOnlyWithoutSSH(t *testing.T) {
	dir, _ := fakeClaude(t)
	// Over SSH the forced command's own arguments are never read: the
	// request is SSH_ORIGINAL_COMMAND, here a refused one.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var sb strings.Builder
	code := Main(ctx, []string{"board"}, env(dir, "nope"), strings.NewReader(""), &sb)
	if code != 2 || !strings.Contains(sb.String(), `"error"`) {
		t.Fatalf("code %d, %s", code, sb.String())
	}
}

// dragon on 8-Dec-2026: one window of seven terminal tabs and Settings, four
// one-tab windows; three Claude Code sessions, in tabs 1, 2 and 5.
func TestWTTabsDragon(t *testing.T) {
	const main, diary = 66572, 66606
	wins := []uiaWindow{
		{Hwnd: main, Tabs: []uiaTab{{Name: "Settings"}, {Name: "dm_voice", Selected: true, Icon: true},
			{Name: "d0m1 => tokens", Icon: true}, {Name: "WG => VCs", Icon: true}, {Name: "d0m1 => x_jobs", Icon: true},
			{Name: "✳ Gmail connector", Icon: true}, {Name: "Windows PowerShell", Icon: true}, {Name: "Windows PowerShell", Icon: true}}},
		{Hwnd: diary, Tabs: []uiaTab{{Name: "Diary worker", Selected: true, Icon: true}}},
	}
	shells := []conShell{ // as EnumWindows found them (not in order)
		{34832, main, 134411768564342991, "powershell.exe"}, {35688, main, 134411768563153182, "powershell.exe"},
		{35312, main, 134411768561886198, "powershell.exe"}, {34972, main, 134411768560617792, "powershell.exe"},
		{34724, main, 134411768559209345, "powershell.exe"}, {34468, main, 134411768558286763, "powershell.exe"},
		{33972, main, 134411768555875200, "powershell.exe"}, {32584, diary, 134411768553963763, "cmd.exe"},
	}
	parent := map[int]int{35540: 35312, 42616: 34468, 47504: 33972, 37852: 35540, 33972: 30124, 34468: 30124, 35312: 30124}
	tabs := wtTabs(wins, shells, parent, []int{35540, 42616, 47504, 99999})
	got := map[string]int{}
	for _, tb := range tabs {
		got[tb.Name] = tb.Pid
		if tb.Name == "Settings" {
			t.Fatalf("the Settings tab is not a terminal: %+v", tb)
		}
	}
	if got["dm_voice"] != 47504 || got["d0m1 => tokens"] != 42616 || got["✳ Gmail connector"] != 35540 || got["WG => VCs"] != 0 {
		t.Fatalf("tabs tied wrongly: %v", got)
	}
	if tabs[0].Index != 1 || !tabs[0].Selected || tabs[0].Shell != "powershell" || tabs[0].Term != "wt" || tabs[0].Window != "66572" {
		t.Fatalf("first tab: %+v", tabs[0])
	}
	if last := tabs[len(tabs)-1]; last.Name != "Diary worker" || last.Shell != "cmd" || last.Index != 1 {
		t.Fatalf("the second window's tab: %+v", last)
	}
	// a split pane: one shell more than tabs, so no tab claims a process
	split := wtTabs(wins[:1], append(shells[:7:7], conShell{40000, main, 134411768570000000, "pwsh.exe"}), parent, []int{35540})
	for _, tb := range split {
		if tb.Pid != 0 {
			t.Fatalf("with a split pane no tab can be tied by order: %+v", tb)
		}
	}
}

func TestShellCommand(t *testing.T) {
	// the monitor probe's process on the Mac, 8-Dec-2026
	line := `/bin/zsh -c source /Users/dom/.claude/shell-snapshots/snapshot-zsh-1796422565627-u54v1z.sh 2>/dev/null || true && \builtin setopt NO_EXTENDED_GLOB 2>/dev/null || true && eval 'sleep 40; echo '"'"'probe'"'"' done' < /dev/null && pwd -P >| /tmp/claude-b1e8-cwd`
	cmd, ok := shellCommand(line)
	if !ok || cmd != `sleep 40; echo 'probe' done` {
		t.Fatalf("got %q %v", cmd, ok)
	}
	if _, ok := shellCommand(`node /x/mcp-server.js`); ok {
		t.Fatal("an MCP server is not a shell")
	}
}

func TestBackgroundWork(t *testing.T) {
	dir := t.TempDir()
	tr := filepath.Join(dir, "s.jsonl")
	os.WriteFile(tr, nil, 0o600)
	os.MkdirAll(filepath.Join(dir, "s", "subagents"), 0o700)
	os.MkdirAll(filepath.Join(dir, "s", "workflows"), 0o700)
	w := func(name, body string) { os.WriteFile(filepath.Join(dir, "s", name), []byte(body), 0o600) }
	w("subagents/agent-a1.meta.json", `{"agentType":"general-purpose","description":"AMA speed","requestShape":"background"}`)
	w("subagents/agent-a1.jsonl", "{}\n")
	w("subagents/agent-a2.meta.json", `{"agentType":"general-purpose","description":"done one","requestShape":"background","finished":true}`)
	w("subagents/agent-a3.meta.json", `{"agentType":"Explore","description":"in the turn","requestShape":"foreground"}`)
	w("workflows/wf_1.json", `{"runId":"wf_1","workflowName":"review","summary":"Review it","status":"running","startTime":5}`)
	w("workflows/wf_2.json", `{"runId":"wf_2","workflowName":"old","status":"completed"}`)
	agents, flows := backgroundWork(tr, time.Now().Add(-time.Hour).UnixMilli())
	if len(agents) != 1 || agents[0].ID != "a1" || agents[0].Desc != "AMA speed" || agents[0].Last == 0 {
		t.Fatalf("agents %+v", agents)
	}
	if len(flows) != 1 || flows[0].Name != "review" {
		t.Fatalf("flows %+v", flows)
	}
	// an unfinished agent silent for more than two hours died
	old := time.Now().Add(-3 * time.Hour)
	os.Chtimes(filepath.Join(dir, "s", "subagents", "agent-a1.meta.json"), old, old)
	os.Chtimes(filepath.Join(dir, "s", "subagents", "agent-a1.jsonl"), old, old)
	if a, _ := backgroundWork(tr, time.Now().Add(-5*time.Hour).UnixMilli()); len(a) != 0 {
		t.Fatalf("a silent agent counted: %+v", a)
	}
	// files from before the session started don't count
	if a, _ := backgroundWork(tr, time.Now().Add(time.Hour).UnixMilli()); len(a) != 0 {
		t.Fatalf("an agent from before the session: %+v", a)
	}
}
