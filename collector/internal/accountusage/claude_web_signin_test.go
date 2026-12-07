package accountusage

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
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
	p, err := SignInFor(dir, "a@example.com", SignInLine{}, hashOf, now)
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
	if p, _ = SignInFor(dir, "A@example.com", SignInLine{}, hashOf, now); p.Slot != 1 {
		t.Fatalf("the same account got #%d", p.Slot)
	}
	// Another account while #1 was never signed in and its window is
	// closed: #1 is reused for it.
	if p, _ = SignInFor(dir, "b@example.com", SignInLine{}, hashOf, now); p.Slot != 1 || readReader(p.Dir).Wanted != "b@example.com" {
		t.Fatalf("an unused profile was not reused: #%d", p.Slot)
	}

	// #1 signed in as a@ (account uuid "u1"): a link by its hash, or by its
	// email, opens #1; a link for c@ makes #2.
	writeReader(p.Dir, ClaudeReader{AccountUUID: "u1", Email: "a@example.com", State: ReaderOK, AttemptAt: now, ReadAt: now})
	if p, _ = SignInFor(dir, "", SignInLine{Acct: "a_u1"}, hashOf, now); p.Slot != 1 {
		t.Fatalf("by hash: #%d", p.Slot)
	}
	if p, _ = SignInFor(dir, "a@example.com", SignInLine{}, nil, now); p.Slot != 1 {
		t.Fatalf("by email: #%d", p.Slot)
	}
	if r := readReader(p.Dir); r.Wanted != "" || r.AccountUUID != "u1" {
		t.Fatalf("a signed-in profile's record changed: %+v", r)
	}
	if p, _ = SignInFor(dir, "c@example.com", SignInLine{Acct: "a_other"}, hashOf, now); p.Slot != 2 {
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
	page := signInPage(`x"><script>alert(1)</script>@example.com`, 3, passkeysOffered)
	if strings.Contains(page, "<script>alert") || strings.Contains(page, `x">`) {
		t.Fatal("the email reached the page unescaped")
	}
	if !strings.Contains(page, "sign-in #3") || !strings.Contains(page, claudeWebBase+"/login") {
		t.Fatal("the page lacks its number or the sign-in address")
	}
	if any := signInPage("", 1, passkeysOffered); !strings.Contains(any, "the Claude account this collector should watch") {
		t.Fatal("no account: the page should say any account")
	}
	if strings.Contains(page, "passkey") || strings.Contains(page, "{{") {
		t.Fatal("an ordinary window's page says nothing about passkeys")
	}
}

// On a machine that cannot use a phone's passkey the sign-in window is
// started without the browser's passkey interface, and its page says so;
// a window already open keeps the way it was started, so its page asks for
// it to be closed and opened again.
func TestSignInWindowPasskeys(t *testing.T) {
	cases := []struct {
		name                      string
		keep, phone, open, hidden bool
		hide                      bool
		note                      passkeyNote
	}{
		{"a phone's passkey works here", false, true, false, false, false, passkeysOffered},
		{"no Bluetooth", false, false, false, false, true, passkeysHidden},
		{"no Bluetooth, passkeys asked for", true, false, false, false, false, passkeysOffered},
		{"no Bluetooth, an old window open", false, false, true, false, true, passkeysReopen},
		{"no Bluetooth, its own window open", false, false, true, true, true, passkeysHidden},
		{"passkeys asked for, a window without them open", true, false, true, true, false, passkeysReopen},
		{"Bluetooth back, a window without them open", false, true, true, true, false, passkeysReopen},
		{"a phone's passkey works, a window open", false, true, true, false, false, passkeysOffered},
	}
	for _, c := range cases {
		if hide, note := passkeyPlan(c.keep, c.phone, c.open, c.hidden); hide != c.hide || note != c.note {
			t.Errorf("%s: hide %v, note %v; want %v, %v", c.name, hide, note, c.hide, c.note)
		}
	}

	with, without := signInArgs("P", "file:///page", true), signInArgs("P", "file:///page", false)
	if !slices.Contains(with, hidePasskeysArg) || slices.Contains(without, hidePasskeysArg) {
		t.Fatalf("switch: %v / %v", with, without)
	}
	for _, args := range [][]string{with, without} {
		if args[0] != "--remote-debugging-port=0" || args[1] != "--user-data-dir=P" || args[len(args)-1] != "file:///page" || !slices.Contains(args, "--new-window") {
			t.Fatalf("the window's command line: %v", args)
		}
		// Only the local debugging port the app reads the window through
		// once it is signed in (claude_web_window.go): no other address, no
		// extension, nothing headless.
		for _, a := range args[1:] {
			if strings.Contains(a, "remote-debugging") || strings.Contains(a, "remote-allow-origins") || strings.Contains(a, "load-extension") || strings.Contains(a, "headless") {
				t.Fatalf("the sign-in window must be an ordinary one: %v", args)
			}
		}
	}

	hidden := signInPage("a@example.com", 2, passkeysHidden)
	for _, want := range []string{"This window offers no passkeys", "Insert your security key into the USB port", "the code or approval still goes to your phone", "tokenmaxr claude-web login --passkeys 2"} {
		if !strings.Contains(hidden, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	reopen := signInPage("a@example.com", 2, passkeysReopen)
	if !strings.Contains(reopen, "Close this window, then open it again") || strings.Contains(reopen, "offers no passkeys") {
		t.Error("an open window's page asks for it to be opened again")
	}
	for _, p := range []string{hidden, reopen} {
		if strings.Contains(p, "{{") {
			t.Fatal("a placeholder was left in the page")
		}
	}
}

// The window opened on a machine without Bluetooth: started without
// passkeys, with a page that says so and a note in the profile; asked for,
// they stay.
func TestSignInForHidesPasskeysWithoutBluetooth(t *testing.T) {
	fakeBrowser(t)
	old := phonePasskeys
	phonePasskeys = func() bool { return false }
	t.Cleanup(func() { phonePasskeys = old })
	dir := t.TempDir()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	p, err := SignInFor(dir, "a@example.com", SignInLine{}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := os.ReadFile(filepath.Join(p.Dir, signInPageFile))
	if !strings.Contains(string(page), "This window offers no passkeys") || !windowHidesPasskeys(p.Dir) {
		t.Fatalf("no Bluetooth: the page and the profile should say passkeys are off (note %v)", windowHidesPasskeys(p.Dir))
	}
	waitClosed(t, p.Dir)
	if err := SignInClaudeProfile(dir, p.Slot, true); err != nil {
		t.Fatal(err)
	}
	page, _ = os.ReadFile(filepath.Join(p.Dir, signInPageFile))
	if strings.Contains(string(page), "passkeys") || windowHidesPasskeys(p.Dir) {
		t.Fatal("passkeys asked for: an ordinary window")
	}

	// A machine that can use a phone's passkey: an ordinary window.
	phonePasskeys = func() bool { return true }
	waitClosed(t, p.Dir)
	if _, err := AddClaudeProfile(dir, "a@example.com", false); err != nil {
		t.Fatal(err)
	}
	page, _ = os.ReadFile(filepath.Join(p.Dir, signInPageFile))
	if strings.Contains(string(page), "passkeys") || windowHidesPasskeys(p.Dir) {
		t.Fatal("Bluetooth: an ordinary window")
	}
}

// waitClosed waits for the fake browser (which exits at once) to let go of
// the profile, as a window that was closed.
func waitClosed(t *testing.T, profile string) {
	t.Helper()
	for i := 0; i < 100 && profileInUse(profile); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if profileInUse(profile) {
		t.Fatal("the fake browser still holds the profile")
	}
}

func TestSignInForKeepsTheDashboardLine(t *testing.T) {
	fakeBrowser(t)
	dir := t.TempDir()
	now := time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)
	hashOf := func(uuid string) string { return "a_" + uuid }
	line := SignInLine{Acct: "a_u1", Org: "a_org|o1", Kind: "personal"}
	p, err := SignInFor(dir, "a@example.com", line, hashOf, now)
	if err != nil || readReader(p.Dir).For != line {
		t.Fatalf("the line was not kept: %+v %v", readReader(p.Dir), err)
	}
	// The same line again, by its account alone: the same profile.
	if p, _ = SignInFor(dir, "", SignInLine{Acct: "a_u1"}, hashOf, now); p.Slot != 1 {
		t.Fatalf("by the line's account: #%d", p.Slot)
	}
	// A line from an older dashboard (account only) leaves the kept one.
	if r := readReader(p.Dir); r.For != line {
		t.Fatalf("an incomplete line replaced the kept one: %+v", r.For)
	}
	// A reading keeps it.
	r := readReader(p.Dir)
	r.AccountUUID, r.Orgs, r.State, r.AttemptAt = "u1", []string{"o1"}, ReaderOK, now.Add(time.Minute)
	writeReader(p.Dir, r)
	if got := readReader(p.Dir).For; got != line {
		t.Fatalf("lost: %+v", got)
	}
}

// A row signed in here opens that account's own profile on its usage page,
// and the profile is read again once that window is closed.
func TestOpenClaudeUsage(t *testing.T) {
	fakeBrowser(t)
	dir := t.TempDir()
	now := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	hashOf := func(uuid string) string { return "a_" + uuid }
	for _, email := range []string{"a@example.com", "b@example.com"} {
		if _, err := SignInFor(dir, email, SignInLine{}, hashOf, now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		// Both windows were closed unused: the next sign-in takes a new profile.
		p, _ := ClaudeProfileFor(dir, 1)
		if email == "b@example.com" {
			p, _ = ClaudeProfileFor(dir, 2)
		}
		writeReader(p.Dir, ClaudeReader{AccountUUID: map[string]string{"a@example.com": "u1", "b@example.com": "u2"}[email], Email: email,
			State: ReaderOK, AttemptAt: now.Add(-30 * time.Minute), ReadAt: now.Add(-30 * time.Minute)})
	}
	p, err := OpenClaudeUsage(dir, "a_u2", hashOf, now, true)
	if err != nil || p.Slot != 2 || !p.InUse {
		t.Fatalf("the profile reading u2: %+v, %v", p, err)
	}
	r := readReader(p.Dir)
	if !r.SignInAt.Equal(now) || r.AccountUUID != "u2" || r.Wanted != "" {
		t.Fatalf("its record: %+v", r)
	}
	if q, _ := ClaudeProfileFor(dir, 2); !q.due(now.Add(time.Minute)) {
		t.Fatal("not read again once its window is closed")
	}
	if one := readReader(filepath.Join(dir, "claude")); !one.SignInAt.IsZero() {
		t.Fatalf("the other profile was touched: %+v", one)
	}
	for _, acct := range []string{"a_u3", ""} {
		if _, err := OpenClaudeUsage(dir, acct, hashOf, now, false); !errors.Is(err, ErrNoProfile) {
			t.Errorf("no profile here reads %q, yet: %v", acct, err)
		}
	}
	if _, err := OpenClaudeUsage(dir, "a_u1", nil, now, false); err == nil {
		t.Error("opened without a way to hash the accounts")
	}
}

// A Console sign-in tab comes first in the window, the usage page last.
func TestWindowArgs(t *testing.T) {
	plain := windowArgs("p", "https://claude.ai/settings/usage", false, nil)
	if plain[len(plain)-1] != "https://claude.ai/settings/usage" || !slices.Equal(plain, signInArgs("p", "https://claude.ai/settings/usage", false)) {
		t.Fatalf("plain: %q", plain)
	}
	got := windowArgs("p", "https://claude.ai/settings/usage", true, []string{claudeConsoleLogin()})
	n := len(got)
	if n != len(plain)+2 || got[n-2] != claudeConsoleLogin() || got[n-1] != "https://claude.ai/settings/usage" || got[n-3] != hidePasskeysArg {
		t.Fatalf("with the Console: %q", got)
	}
}

func TestSignInStatus(t *testing.T) {
	now := time.Date(2026, 12, 5, 6, 40, 0, 0, time.UTC)
	hashOf := func(id string) string { return "a_" + id }
	line := SignInLine{Acct: "a_u1", Org: "a_org|o1", Kind: "team"}
	opened, tried := now.Add(-5*time.Minute), now.Add(-10*time.Minute)
	for _, c := range []struct {
		name   string
		p      ClaudeProfile
		status string
		at     time.Time
	}{
		{"no line", ClaudeProfile{ClaudeReader: ClaudeReader{SignInAt: opened}, InUse: true}, "", time.Time{}},
		{"window open", ClaudeProfile{ClaudeReader: ClaudeReader{For: line, SignInAt: opened, AttemptAt: tried}, InUse: true}, ReaderWindowOpen, opened},
		{"window open for an hour", ClaudeProfile{ClaudeReader: ClaudeReader{For: line, SignInAt: now.Add(-time.Hour), AttemptAt: now.Add(-2 * time.Hour)}, InUse: true}, ReaderWindowOpen, now.Truncate(30 * time.Minute)},
		{"window opened just now", ClaudeProfile{ClaudeReader: ClaudeReader{For: line, SignInAt: now.Add(-5 * time.Second)}}, ReaderWindowOpen, now.Add(-5 * time.Second)},
		{"closed, not read yet", ClaudeProfile{ClaudeReader: ClaudeReader{For: line, SignInAt: opened, AttemptAt: tried}}, ReaderReading, opened},
		{"reads the line", ClaudeProfile{ClaudeReader: ClaudeReader{For: line, AccountUUID: "u1", Orgs: []string{"o2", "o1"}, State: ReaderOK, SignInAt: tried, AttemptAt: opened}}, "", time.Time{}},
		{"reads the account, not the line's organisation", ClaudeProfile{ClaudeReader: ClaudeReader{For: line, AccountUUID: "u1", Orgs: []string{"o2"}, State: ReaderOK, SignInAt: tried, AttemptAt: opened}}, ReaderRemoved, opened},
		{"the account, signed out", ClaudeProfile{ClaudeReader: ClaudeReader{For: line, AccountUUID: "u1", State: ReaderSignedOut, SignInAt: tried, AttemptAt: opened}}, "", time.Time{}},
		{"another account", ClaudeProfile{ClaudeReader: ClaudeReader{For: line, AccountUUID: "u2", Orgs: []string{"o1"}, State: ReaderOK, SignInAt: tried, AttemptAt: opened}}, ReaderOtherAccount, opened},
		{"closed without signing in", ClaudeProfile{ClaudeReader: ClaudeReader{For: line, State: ReaderSignedOut, SignInAt: tried, AttemptAt: opened}}, ReaderRemoved, opened},
		{"browser check", ClaudeProfile{ClaudeReader: ClaudeReader{For: line, State: "error", Error: `the Claude usage page did not load its usage in time (the page was /settings/usage, "Just a moment...")`, SignInAt: tried, AttemptAt: opened}}, ReaderBlocked, opened},
		{"another failure", ClaudeProfile{ClaudeReader: ClaudeReader{For: line, State: "error", Error: "the browser did not start in time", SignInAt: tried, AttemptAt: opened}}, ReaderFailed, opened},
	} {
		status, at, ok := c.p.SignInStatus(hashOf, now)
		if status != c.status || ok != (c.status != "") || !at.Equal(c.at) {
			t.Errorf("%s: %q %v %v", c.name, status, at, ok)
		}
	}
}

// A Console sign-in opens the account's own window where a profile here
// reads it, else a window for the Console alone, the same one each time,
// which a claude.ai sign-in never takes (owner direction 2026-12-07).
func TestConsoleSignInFor(t *testing.T) {
	fakeBrowser(t)
	dir := t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	hashOf := func(uuid string) string { return "a_" + uuid }

	// #1 reads a@ (account "u1"): its own window.
	one, err := SignInFor(dir, "a@example.com", SignInLine{}, hashOf, now)
	if err != nil {
		t.Fatal(err)
	}
	writeReader(one.Dir, ClaudeReader{AccountUUID: "u1", Email: "a@example.com", State: ReaderOK, AttemptAt: now, ReadAt: now})
	if p, err := ConsoleSignInFor(dir, "a@example.com", SignInLine{Acct: "a_u1"}, hashOf, now); err != nil || p.Slot != 1 || p.ConsoleOnly {
		t.Fatalf("read here: %+v, %v", p, err)
	}
	// The window opens on a page that says which sign-in is missing.
	page, _ := os.ReadFile(filepath.Join(one.Dir, consolePageFile))
	if s := string(page); !strings.Contains(s, "Sign in to the Claude Console as") || !strings.Contains(s, "a@example.com") ||
		!strings.Contains(s, "claude.ai is signed in here") {
		t.Fatalf("the Console page for an account read here:\n%s", s)
	}

	// b@ is read on another machine: a window for the Console alone, #2.
	line := SignInLine{Acct: "a_u2", Org: "o_2", Kind: "personal"}
	p, err := ConsoleSignInFor(dir, "b@example.com", line, hashOf, now)
	if err != nil || p.Slot != 2 || !p.ConsoleOnly || p.Wanted != "b@example.com" || p.For != line || !p.SignInAt.Equal(now) {
		t.Fatalf("read elsewhere: %+v, %v", p, err)
	}
	if page, _ := os.ReadFile(filepath.Join(p.Dir, consolePageFile)); !strings.Contains(string(page), "Another of your machines reads this account") {
		t.Fatalf("the Console page for an account read elsewhere:\n%s", page)
	}
	if p, _ = ConsoleSignInFor(dir, "b@example.com", line, hashOf, now); p.Slot != 2 {
		t.Fatalf("again: #%d", p.Slot)
	}
	// It says nothing of claude.ai's sign-in for the line.
	if two, _ := ClaudeProfileFor(dir, 2); func() bool { _, _, ok := two.SignInStatus(hashOf, now); return ok }() {
		t.Fatal("a Console window spoke for the line's claude.ai sign-in")
	}
	// A claude.ai sign-in, even for b@, never takes it.
	if q, _ := SignInFor(dir, "b@example.com", SignInLine{}, hashOf, now); q.Slot == 2 {
		t.Fatal("a claude.ai sign-in took the Console's window")
	}
	if q, _ := SignInFor(dir, "c@example.com", SignInLine{}, hashOf, now); q.Slot == 2 {
		t.Fatal("a claude.ai sign-in took the Console's window")
	}
}

// A click on an account's API figure opens the Console's billing page in the
// profile here signed in to the Console for it, else in the one that reads
// it here; nothing here knows it, a window for the Console's sign-in alone.
func TestOpenConsoleBilling(t *testing.T) {
	fakeBrowser(t)
	dir := t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	hashOf := func(uuid string) string { return "a_" + uuid }
	if claudeConsoleBilling() != "https://platform.claude.com/spending/billing" {
		t.Fatalf("billing page %q", claudeConsoleBilling())
	}

	// #1 reads a@ (account "u1"), not signed in to the Console: it opens there.
	one, err := SignInFor(dir, "a@example.com", SignInLine{}, hashOf, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	writeReader(one.Dir, ClaudeReader{AccountUUID: "u1", Email: "a@example.com", State: ReaderOK, AttemptAt: now.Add(-time.Hour), ReadAt: now.Add(-time.Hour)})
	line := SignInLine{Acct: "a_u1"}
	if p, err := OpenConsoleBilling(dir, "a@example.com", line, hashOf, now); err != nil || p.Slot != 1 || !p.SignInAt.Equal(now) {
		t.Fatalf("read here: %+v, %v", p, err)
	}
	// A Console-only profile for it, signed in to the Console: that one.
	two, err := ConsoleSignInFor(dir, "other@example.com", SignInLine{Acct: "a_u9"}, hashOf, now)
	if err != nil || two.Slot != 2 {
		t.Fatalf("a second profile: %+v, %v", two, err)
	}
	r := readReader(two.Dir)
	r.For, r.Wanted, r.Console = line, "a@example.com", ConsoleOK
	writeReader(two.Dir, r)
	if p, err := OpenConsoleBilling(dir, "a@example.com", line, hashOf, now); err != nil || p.Slot != 2 {
		t.Fatalf("signed in to the Console: %+v, %v", p, err)
	}
	// b@ is known to no profile here: the Console's sign-in, in a new one.
	if p, err := OpenConsoleBilling(dir, "b@example.com", SignInLine{Acct: "a_u2"}, hashOf, now); err != nil || p.Slot != 3 || !p.ConsoleOnly {
		t.Fatalf("known nowhere here: %+v, %v", p, err)
	}
}
