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
