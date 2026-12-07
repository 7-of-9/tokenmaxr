package accountusage

import (
	"encoding/json"
	"testing"
	"time"
)

const (
	testConsoleOrg = "0c0c0c0c-0000-4000-8000-00000000000c"
	testLinkBody   = `{"status":"linked","link":{"console_org":{"id":"` + testConsoleOrg + `","name":"ACME"}},"monthly_credit_usd":200,"next_grant_at":"2026-12-15T00:00:00Z"}`
)

// The Console's credits answer as it was on 2026-12-06 (amounts changed).
const testCreditsBody = `{"amount":0,"amount_without_scoped_credits":0,"promo_tranches":[
 {"remaining_amount_minor_units":12345,"granted_amount_minor_units":20000,"currency":"USD","program_id":"subscription_api_credit","name":"API credit (Ultra)","granted_at":"2026-11-15T00:00:00Z","expires_at":"2026-12-18T00:00:00Z","shown_expires_at":"2026-12-15T00:00:00Z"},
 {"remaining_amount_minor_units":500,"granted_amount_minor_units":500,"currency":"USD","program_id":"subscription_api_credit","granted_at":"2026-10-15T00:00:00Z","expires_at":"2026-11-18T00:00:00Z","shown_expires_at":"2026-11-15T00:00:00Z"},
 {"remaining_amount_minor_units":1000,"granted_amount_minor_units":1000,"currency":"USD","program_id":"startup_program","expires_at":"2027-06-01T00:00:00Z"}
]}`

func TestClaudeConsoleCreditOf(t *testing.T) {
	now := time.Date(2026, 12, 6, 9, 30, 15, 0, time.UTC)
	c := ClaudeConsoleCreditOf(200, []byte(testCreditsBody), now)
	// The plan's grant that has not expired; not the expired one, not another program's.
	if c == nil || c.State != ConsoleOK || c.Remaining != 12345 || c.Granted != 20000 || c.Currency != "USD" {
		t.Fatalf("got %+v", c)
	}
	if c.ExpiresAt == nil || !c.ExpiresAt.Equal(time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("expiry: the Console's shown one, got %v", c.ExpiresAt)
	}
	if !c.ObservedAt.Equal(now.Truncate(time.Second)) {
		t.Fatalf("observed %v", c.ObservedAt)
	}
	// Signed out of the Console: its "invalid session" answer.
	for _, tc := range []struct {
		status int
		body   string
	}{{403, `{"type":"error","error":{"type":"permission_error","message":"Invalid authorization","details":{"error_code":"account_session_invalid"}}}`}, {401, `{}`}} {
		if c := ClaudeConsoleCreditOf(tc.status, []byte(tc.body), now); c == nil || c.State != ConsoleSignedOut {
			t.Errorf("%d: %+v", tc.status, c)
		}
	}
	// Anything else says nothing: another refusal, an error, a page, no tranches.
	for _, tc := range []struct {
		status int
		body   string
	}{{403, `{"type":"error","error":{"type":"permission_error","message":"Permission denied"}}`}, {500, `{}`}, {200, `<html>`}, {200, `{"amount":0}`}, {429, ``}} {
		if c := ClaudeConsoleCreditOf(tc.status, []byte(tc.body), now); c != nil {
			t.Errorf("%d %s: %+v", tc.status, tc.body, c)
		}
	}
	// No grant of the plan's: nothing left of it.
	if c := ClaudeConsoleCreditOf(200, []byte(`{"promo_tranches":[]}`), now); c == nil || c.State != ConsoleOK || c.Remaining != 0 || c.Granted != 0 || c.ExpiresAt != nil {
		t.Fatalf("no tranches: %+v", c)
	}
	// Amounts that make no sense are left out.
	bad := `{"promo_tranches":[{"remaining_amount_minor_units":300,"granted_amount_minor_units":200,"program_id":"subscription_api_credit"},{"remaining_amount_minor_units":-1,"granted_amount_minor_units":200,"program_id":"subscription_api_credit"},{"granted_amount_minor_units":200,"program_id":"subscription_api_credit"}]}`
	if c := ClaudeConsoleCreditOf(200, []byte(bad), now); c == nil || c.Remaining != 0 || c.Granted != 0 {
		t.Fatalf("bad amounts: %+v", c)
	}
}

func TestConsoleOrgOf(t *testing.T) {
	if got := consoleOrgOf([]byte(testLinkBody)); got != testConsoleOrg {
		t.Fatalf("got %q", got)
	}
	for _, body := range []string{
		`{"status":"unlinked"}`,
		`{"status":"linked","link":{"console_org":{"id":"../../x"}}}`,
		`{"status":"linked"}`,
		`not json`,
		``,
	} {
		if got := consoleOrgOf([]byte(body)); got != "" {
			t.Errorf("%s: %q", body, got)
		}
	}
}

const (
	testConsoleAccount = "0a0a0a0a-0000-4000-8000-00000000000a"
	testClaudeOrg      = "0b0b0b0b-0000-4000-8000-00000000000b"
	testOtherConsole   = "0d0d0d0d-0000-4000-8000-00000000000d"
)

// testSession is the Console session script's answer (as on 2026-12-07,
// amounts changed): the session's account, one organisation linked to a
// claude.ai plan, one that is not.
func testSession(t *testing.T) string {
	t.Helper()
	pair := func(status int, body string) []any { return []any{status, body} }
	b, err := json.Marshal(map[string]any{
		"account": pair(200, `{"uuid":"`+testConsoleAccount+`","email_address":"owner@example.com","memberships":[]}`),
		"orgs": []map[string]any{
			{"id": testConsoleOrg, "link": `{"status":"linked","link":{"organization":{"id":"` + testClaudeOrg + `","name":"owner@example.com's Organization"},"linked_at":"2026-12-03T06:55:19Z"},"plan":"max_20x","monthly_credit_usd_cents":20000}`,
				"credits": pair(200, testCreditsBody)},
			{"id": testOtherConsole, "link": `{"status":"unlinked"}`, "credits": pair(200, testCreditsBody)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A Console session says whose it is and, for each organisation a plan
// grants credit to, the claude.ai organisation and what is left.
func TestConsoleSessionOf(t *testing.T) {
	now := time.Date(2026, 12, 6, 9, 30, 0, 0, time.UTC)
	s := consoleSessionOf(testSession(t), now)
	if s == nil || s.SignedOut || s.Account != testConsoleAccount || s.Email != "owner@example.com" || len(s.Orgs) != 1 {
		t.Fatalf("got %+v", s)
	}
	o := s.Orgs[0]
	if o.ConsoleOrg != testConsoleOrg || o.ClaudeOrg != testClaudeOrg || o.Monthly != 20000 || o.Credit.Remaining != 12345 || o.Credit.Granted != 20000 {
		t.Fatalf("org %+v", o)
	}
	// Signed out of the Console.
	out := `{"account":[403,"{\"error\":{\"details\":{\"error_code\":\"account_session_invalid\"}}}"],"orgs":[]}`
	if s := consoleSessionOf(out, now); s == nil || !s.SignedOut {
		t.Fatalf("signed out: %+v", s)
	}
	// Not understood: nothing.
	for _, v := range []string{``, `x`, `{}`, `{"account":[500,""]}`, `{"account":[200,"{\"uuid\":\"../x\"}"]}`} {
		if s := consoleSessionOf(v, now); s != nil {
			t.Errorf("%s: %+v", v, s)
		}
	}
}

// The session's answer goes on the organisations whose credit goes to one of
// its Console organisations; a signed-out session marks them so.
func TestApplySession(t *testing.T) {
	now := time.Date(2026, 12, 6, 9, 30, 0, 0, time.UTC)
	site := &claudeSite{pages: []claudeOrgPage{
		{org: "o1", credit: []byte(testLinkBody)},
		{org: "o2", credit: []byte(`{"status":"unlinked"}`)},
		{org: "o3"},
	}}
	applySession(site, consoleSessionOf(testSession(t), now))
	if site.console == nil || site.pages[0].console == nil || site.pages[0].console.Remaining != 12345 || site.pages[1].console != nil || site.pages[2].console != nil {
		t.Fatalf("got %+v", site.pages)
	}
	if !consoleLinked(site) || consoleLinked(&claudeSite{pages: site.pages[1:]}) {
		t.Fatal("linked")
	}
	site = &claudeSite{pages: []claudeOrgPage{{org: "o1", credit: []byte(testLinkBody)}}}
	applySession(site, &consoleSession{SignedOut: true, At: now})
	if c := site.pages[0].console; c == nil || c.State != ConsoleSignedOut {
		t.Fatalf("signed out: %+v", c)
	}
	applySession(site, nil)
	if sessionState(nil) != "" || sessionState(site.console) != ConsoleSignedOut || sessionState(&consoleSession{}) != ConsoleOK {
		t.Fatal("states")
	}
}

// What a session said is kept per claude.ai organisation and read back.
func TestConsoleReadings(t *testing.T) {
	now := time.Date(2026, 12, 6, 9, 30, 0, 0, time.UTC)
	dir := t.TempDir()
	writeConsoleReadings(dir, consoleSessionOf(testSession(t), now))
	writeConsoleReadings(dir, &consoleSession{SignedOut: true})
	writeConsoleReadings(dir, nil)
	got := ReadClaudeConsole(dir)
	if len(got) != 1 || got[0].AccountUUID != testConsoleAccount || got[0].OrgUUID != testClaudeOrg || got[0].Credit.Remaining != 12345 || got[0].Monthly != 20000 {
		t.Fatalf("got %+v", got)
	}
	// The claude.ai readings beside them are not taken for one.
	if len(ReadClaudeWeb(dir)) != 0 {
		t.Fatal("read as a website reading")
	}
}

// Read again soon after a possible Console sign-in, and every few minutes
// once the window has been open a while.
func TestConsoleRecheckAfter(t *testing.T) {
	if consoleRecheckAfter(time.Minute) != consoleRecheck || consoleRecheckAfter(2*time.Hour) != consoleLaterRecheck {
		t.Fatal("recheck")
	}
}

func TestConsoleTab(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://platform.claude.com/dashboard":             true,
		"https://platform.claude.com/settings/billing":      true,
		"https://platform.claude.com/login?returnTo=%2F":    false,
		"https://platform.claude.com/":                      false,
		"https://platform.claude.com/docs/en/home":          false,
		"https://claude.ai/settings/usage":                  false,
		"https://platform.claude.com.example.com/dashboard": false,
		"http://platform.claude.com/dashboard":              false,
		"https://accounts.google.com/o/oauth2/v2/auth?x=1":  false,
	} {
		if got := consoleTab(windowTab{Type: "page", URL: raw, WS: "ws://x"}); got != want {
			t.Errorf("%s: %v", raw, got)
		}
	}
	if consoleTab(windowTab{Type: "page", URL: "https://platform.claude.com/dashboard", WS: "ws://x", Title: "Just a moment..."}) {
		t.Error("the browser check counted")
	}
	if consoleTab(windowTab{Type: "service_worker", URL: "https://platform.claude.com/dashboard", WS: "ws://x"}) {
		t.Error("a worker counted")
	}
}

func TestConsoleState(t *testing.T) {
	ok := &ClaudeConsoleCredit{State: ConsoleOK}
	out := &ClaudeConsoleCredit{State: ConsoleSignedOut}
	for _, tc := range []struct {
		in   []ClaudeWebReading
		want string
	}{
		{nil, ""},
		{[]ClaudeWebReading{{}}, ""},
		{[]ClaudeWebReading{{Console: ok}, {}}, ConsoleOK},
		{[]ClaudeWebReading{{Console: ok}, {Console: out}}, ConsoleSignedOut},
	} {
		if got := consoleState(tc.in); got != tc.want {
			t.Errorf("%+v: %q", tc.in, got)
		}
	}
}

// Read again soon while a window's Console tab may just have been signed in,
// in the half hour after the window opened.
func TestWindowDueConsole(t *testing.T) {
	now := time.Date(2026, 12, 6, 9, 30, 0, 0, time.UTC)
	p := ClaudeProfile{InUse: true, Dir: t.TempDir()}
	p.State, p.Console, p.AttemptAt, p.SignInAt = ReaderOK, ConsoleSignedOut, now.Add(-40*time.Second), now.Add(-5*time.Minute)
	// No window answers here, so no tab is on the Console: the minute's turn.
	if p.WindowDue(now) {
		t.Fatal("due with no Console tab")
	}
	if !p.WindowDue(now.Add(20 * time.Second)) {
		t.Fatal("not due a minute after its last reading")
	}
}
