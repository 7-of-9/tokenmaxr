package walkie

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// What Claude Code writes when a message is typed while it works, then taken (copied from a 2.1.346 transcript,
// 14-Dec-2026), and when it is typed at an idle prompt.
const (
	lineEnqueue = `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-12-14T06:33:05.995Z","sessionId":"x","content":"Trial raw chord: reply with just the word APRICOT."}`
	lineRemove  = `{"type":"queue-operation","operation":"remove","timestamp":"2026-12-14T06:33:08.385Z","sessionId":"x","content":"Trial raw chord: reply with just the word APRICOT."}`
	linePrompt  = `{"type":"user","message":{"role":"user","content":"Trial raw chord: reply with just the word APRICOT."},"uuid":"u1"}`
	lineOther   = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"working"}]}}`
)

func transcriptWith(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "t.jsonl")
	b := ""
	for _, l := range lines {
		b += l + "\n"
	}
	if err := os.WriteFile(p, []byte(b), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTypedArrived(t *testing.T) {
	text := "Trial raw chord: reply with just the word APRICOT."
	for _, c := range []struct {
		name            string
		lines           []string
		arrived, queued bool
	}{
		{"typed at an idle prompt", []string{lineOther, linePrompt}, true, false},
		{"typed while it works: queued", []string{lineOther, lineEnqueue}, true, true},
		{"queued and already taken", []string{lineEnqueue, lineRemove}, true, true},
	} {
		a, q := typedArrived(transcriptWith(t, c.lines...), 0, text)
		if a != c.arrived || q != c.queued {
			t.Errorf("%s: arrived %v queued %v, want %v %v", c.name, a, q, c.arrived, c.queued)
		}
	}
	// only what the transcript gained counts: an older message with the same words is not this one
	p := transcriptWith(t, lineEnqueue, lineRemove)
	st, _ := os.Stat(p)
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString(linePrompt + "\n")
	f.Close()
	if a, q := typedArrived(p, st.Size(), text); !a || q {
		t.Errorf("after an older queued copy: arrived %v queued %v, want true false", a, q)
	}
}

func TestQueueTook(t *testing.T) {
	text := "Trial raw chord: reply with just the word APRICOT."
	if !queueTook(transcriptWith(t, lineEnqueue, lineRemove), 0, text) {
		t.Error("a removed message was not seen as taken")
	}
	old := queueWait
	queueWait = 2
	defer func() { queueWait = old }()
	if queueTook(transcriptWith(t, lineEnqueue, lineOther), 0, text) {
		t.Error("a message still queued was seen as taken")
	}
}

// A session whose state changes is reported at once, not at the next Interval.
func TestBoardSigChanges(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(status string, at int64) {
		b := fmt.Sprintf(`{"pid":%d,"sessionId":"11111111-2222-3333-4444-555555555555","cwd":"/tmp","name":"n","status":%q,"statusUpdatedAt":%d}`, os.Getpid(), status, at)
		if err := os.WriteFile(filepath.Join(dir, "sessions", fmt.Sprintf("%d.json", os.Getpid())), []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("busy", 1)
	a := boardSig(dir)
	if a == "" {
		t.Fatal("a live session is not in the signature")
	}
	if boardSig(dir) != a {
		t.Error("the signature changed with nothing changed")
	}
	write("idle", 2)
	if boardSig(dir) == a {
		t.Error("the signature did not change when the session went idle")
	}
}
