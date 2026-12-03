package accountusage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeBrowser makes every "browser" this package starts the test binary
// itself, which exits at once on the browser's switches: nothing opens.
func fakeBrowser(t *testing.T) {
	t.Helper()
	old := browserCandidates
	browserCandidates = func() []string { return []string{os.Args[0]} }
	t.Cleanup(func() { browserCandidates = old })
}

func TestSignInForChoosesTheProfile(t *testing.T) {
	fakeBrowser(t)
	dir := t.TempDir()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	hashOf := func(uuid string) string { return "a_" + uuid }

	// A link for a@: a new profile, #1, opened for a@, with a page naming it.
	p, err := SignInFor(dir, "a@example.com", "", hashOf, now)
	if err != nil || p.Slot != 1 {
		t.Fatalf("first sign-in: %+v, %v", p, err)
	}
	r := readReader(p.Dir)
	if r.Wanted != "a@example.com" || !r.SignInAt.Equal(now) {
		t.Fatalf("reader record: %+v", r)
	}
	page, _ := os.ReadFile(filepath.Join(p.Dir, signInPageFile))
	if !strings.Contains(string(page), "a@example.com") || !strings.Contains(string(page), "Continue with email") {
		t.Fatal("the page does not name the account or the way in")
	}

	// The same link again: the same profile, not a second empty one.
	if p, _ = SignInFor(dir, "A@example.com", "", hashOf, now); p.Slot != 1 {
		t.Fatalf("the same account got #%d", p.Slot)
	}
	// Another account while #1 was never signed in and its window is
	// closed: #1 is reused for it.
	if p, _ = SignInFor(dir, "b@example.com", "", hashOf, now); p.Slot != 1 || readReader(p.Dir).Wanted != "b@example.com" {
		t.Fatalf("an unused profile was not reused: #%d", p.Slot)
	}

	// #1 signed in as a@ (account uuid "u1"): a link by its hash, or by its
	// email, opens #1; a link for c@ makes #2.
	writeReader(p.Dir, ClaudeReader{AccountUUID: "u1", Email: "a@example.com", State: ReaderOK, AttemptAt: now, ReadAt: now})
	if p, _ = SignInFor(dir, "", "a_u1", hashOf, now); p.Slot != 1 {
		t.Fatalf("by hash: #%d", p.Slot)
	}
	if p, _ = SignInFor(dir, "a@example.com", "", nil, now); p.Slot != 1 {
		t.Fatalf("by email: #%d", p.Slot)
	}
	if r := readReader(p.Dir); r.Wanted != "" || r.AccountUUID != "u1" {
		t.Fatalf("a signed-in profile's record changed: %+v", r)
	}
	if p, _ = SignInFor(dir, "c@example.com", "a_other", hashOf, now); p.Slot != 2 {
		t.Fatalf("a new account got #%d", p.Slot)
	}

	// A sign-in window opened after the last reading makes the profile due
	// as soon as the window is closed.
	one, _ := ClaudeProfileFor(dir, 1)
	r = readReader(one.Dir)
	r.AttemptAt, r.SignInAt = now.Add(-10*time.Minute), now
	writeReader(one.Dir, r)
	if one, _ = ClaudeProfileFor(dir, 1); !one.due(now.Add(time.Minute)) {
		t.Fatal("not due after its sign-in window was opened")
	}
	r.AttemptAt = now.Add(2 * time.Minute)
	writeReader(one.Dir, r)
	if one, _ = ClaudeProfileFor(dir, 1); one.due(now.Add(3 * time.Minute)) {
		t.Fatal("due again right after a reading")
	}
}

func TestSignInPageEscapes(t *testing.T) {
	page := signInPage(`x"><script>alert(1)</script>@example.com`, 3)
	if strings.Contains(page, "<script>alert") || strings.Contains(page, `x">`) {
		t.Fatal("the email reached the page unescaped")
	}
	if !strings.Contains(page, "sign-in #3") || !strings.Contains(page, claudeWebBase+"/login") {
		t.Fatal("the page lacks its number or the sign-in address")
	}
	if any := signInPage("", 1); !strings.Contains(any, "the Claude account this collector should watch") {
		t.Fatal("no account: the page should say any account")
	}
}
