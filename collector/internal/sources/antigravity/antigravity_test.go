package antigravity

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/7-of-9/tokenmaxr/collector/internal/model"
	"github.com/7-of-9/tokenmaxr/collector/internal/sources"
)

func TestParseIncrementalDisjointAndPending(t *testing.T) {
	home := t.TempDir()
	appDir := filepath.Join(home, ".gemini", "antigravity-cli")
	convID := "0a691480-f4de-450a-9ee8-25164209d4ac"
	subID := "sub-1111"
	wsDir := filepath.Join(home, "src", "d0m1.com")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Build conversation_summaries.db with parent + subagent workspace inheritance.
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(appDir, "conversation_summaries.db")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE conversation_summaries (conversation_id text PRIMARY KEY, workspace_uris text NOT NULL, parent_conversation_id text NOT NULL DEFAULT "")`)
	if err != nil {
		t.Fatal(err)
	}
	uris, _ := json.Marshal([]string{"file:///" + filepath.ToSlash(wsDir)})
	if _, err := db.Exec(`INSERT INTO conversation_summaries VALUES (?, ?, '')`, convID, string(uris)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO conversation_summaries VALUES (?, '[]', ?)`, subID, convID); err != nil {
		t.Fatal(err)
	}
	db.Close()

	// Write transcript with two turns: first turn complete, second turn pending reply.
	logDir := filepath.Join(appDir, "brain", convID, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tf := filepath.Join(logDir, "transcript.jsonl")
	part1 := `{"step_index":0,"source":"USER","type":"USER_INPUT","status":"DONE","created_at":"2026-12-08T00:17:40Z","content":"grok this folder"}` + "\n" +
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-08T00:17:46Z","model":"gemini-4-neon-high","input_tokens":10649,"cache_read_tokens":0,"output_tokens":276}` + "\n" +
		`{"step_index":5,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-08T00:17:54Z","model":"gemini-4-neon-high","input_tokens":17150,"cache_read_tokens":10650,"output_tokens":357}` + "\n" +
		`{"step_index":21,"source":"USER","type":"USER_INPUT","status":"DONE","created_at":"2026-12-08T00:19:10Z","content":"add antigravity support"}` + "\n"
	if err := os.WriteFile(tf, []byte(part1), 0o644); err != nil {
		t.Fatal(err)
	}

	origNow := now
	defer func() { now = origNow }()
	now = func() time.Time { return time.Date(2026, 12, 8, 0, 19, 15, 0, time.UTC) }

	env := &sources.Env{
		Home:    home,
		Machine: "BOX",
		Prompts: true,
		TZOffsetMin: func(time.Time) int {
			return 420
		},
		HashID: func(provider, native string) string {
			return model.AccountHash([]byte("0123456789abcdef0123456789abcdef"), provider, native)
		},
		Attribute: func(provider string, ts time.Time, sessionID string, h sources.Hint) (string, string) {
			return "a_1111111111111111", model.AcctBounded
		},
		Label: func(acct string) string { return "dev@example.com" },
	}

	src := New().(*Source)
	if err := src.Prepare(env); err != nil {
		t.Fatal(err)
	}
	if src.workspaces[subID] == "" {
		t.Fatalf("expected subagent %s to inherit parent workspace", subID)
	}
	files, err := src.Files(env)
	if err != nil || len(files) != 1 || files[0] != tf {
		t.Fatalf("Files() = %v, %v", files, err)
	}

	b1, cur1, err := src.Parse(env, tf, sources.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	if len(b1.Usage) != 2 {
		t.Fatalf("want 2 usage events, got %d", len(b1.Usage))
	}
	// Verify disjoint buckets (in=17150, cacheR=10650, out=357).
	u2 := b1.Usage[1]
	if u2.Provider != "google" || u2.Source != "antigravity" || u2.Model != "gemini-4-neon-high" {
		t.Fatalf("unexpected usage metadata: %+v", u2)
	}
	if u2.In != 17150 || u2.CacheR != 10650 || u2.CacheW != 0 || u2.Out != 357 || u2.Calls != 1 {
		t.Fatalf("unexpected tokens: %+v", u2.Tokens)
	}
	if len(b1.Prompts) != 1 || b1.Prompts[0].Model != "gemini-4-neon-high" || b1.Prompts[0].Text != "grok this folder" {
		t.Fatalf("unexpected prompts on pass 1: %+v", b1.Prompts)
	}
	if len(b1.Activity) != 1 || !b1.Activity[0].HasUsage {
		t.Fatalf("unexpected activity on pass 1: %+v", b1.Activity)
	}

	// Append the reply to step 21 and resume from cur1.
	part2 := `{"step_index":22,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-08T00:19:20Z","model":"claude-opus-5-5-high","input_tokens":4433,"cache_read_tokens":48282,"output_tokens":1352}` + "\n"
	f, err := os.OpenFile(tf, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(part2)
	f.Close()

	b2, cur2, err := src.Parse(env, tf, cur1)
	if err != nil {
		t.Fatal(err)
	}
	if len(b2.Usage) != 1 || b2.Usage[0].Model != "claude-opus-5-5-high" {
		t.Fatalf("want 1 usage on pass 2, got %+v", b2.Usage)
	}
	if len(b2.Prompts) != 1 || b2.Prompts[0].Model != "claude-opus-5-5-high" || b2.Prompts[0].Text != "add antigravity support" {
		t.Fatalf("want pending prompt paired with claude-opus-5-5-high, got %+v", b2.Prompts)
	}
	if cur2.Offset <= cur1.Offset {
		t.Fatalf("cursor offset did not advance: %d -> %d", cur1.Offset, cur2.Offset)
	}
}

func TestAccountFromCLILog(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "cli.log")
	content := "I1207 09:00:00.000000 1 server_oauth.go:221] applyAuthResult: email=first@example.com, authMethod=consumer, quotaProject=\n" +
		"I1208 07:21:40.466114 1 server_oauth.go:221] applyAuthResult: email=second@example.com, authMethod=consumer, quotaProject=\n"
	if err := os.WriteFile(logPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	ref := time.Date(2026, 12, 8, 8, 0, 0, 0, time.Local)
	_ = os.Chtimes(logPath, ref, ref)

	id, label, ok := Account(home)
	if !ok || id != "second@example.com" || label != "second@example.com" {
		t.Fatalf("Account() = %q, %q, %v", id, label, ok)
	}
}
