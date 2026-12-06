package accountusage

import (
	"errors"
	"strings"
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

// A reading asks the Console once for each Console organisation and puts
// the answer on every claude.ai organisation linked to it.
func TestReadConsole(t *testing.T) {
	now := time.Date(2026, 12, 6, 9, 30, 0, 0, time.UTC)
	site := &claudeSite{pages: []claudeOrgPage{
		{org: "o1", credit: []byte(testLinkBody)},
		{org: "o2", credit: []byte(testLinkBody)},
		{org: "o3", credit: []byte(`{"status":"unlinked"}`)},
		{org: "o4"},
	}}
	var asked []string
	readConsole(func(script string) (string, error) {
		asked = append(asked, script)
		if !strings.Contains(script, `"/api/organizations/`+testConsoleOrg+`/prepaid/credits"`) {
			t.Fatalf("asked %s", script)
		}
		return "200\n" + testCreditsBody, nil
	}, site, now)
	if len(asked) != 1 {
		t.Fatalf("asked %d times", len(asked))
	}
	for i, p := range site.pages {
		if linked := i < 2; (p.console != nil) != linked || (linked && p.console.Remaining != 12345) {
			t.Errorf("page %d: %+v", i, p.console)
		}
	}
	// A failed request or an answer not understood leaves them without one.
	site = &claudeSite{pages: []claudeOrgPage{{org: "o1", credit: []byte(testLinkBody)}}}
	readConsole(func(string) (string, error) { return "", errors.New("gone") }, site, now)
	readConsole(func(string) (string, error) { return "", nil }, site, now)
	readConsole(func(string) (string, error) { return "x\n{}", nil }, site, now)
	if site.pages[0].console != nil {
		t.Fatalf("got %+v", site.pages[0].console)
	}
	readConsole(func(string) (string, error) {
		return `403` + "\n" + `{"error":{"details":{"error_code":"account_session_invalid"}}}`, nil
	}, site, now)
	if c := site.pages[0].console; c == nil || c.State != ConsoleSignedOut {
		t.Fatalf("signed out: %+v", c)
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
	p.State, p.Console, p.AttemptAt, p.SignInAt = ReaderOK, ConsoleSignedOut, now.Add(-time.Minute), now.Add(-5*time.Minute)
	// No window answers here, so no tab is on the Console: the hourly turn.
	if p.WindowDue(now) {
		t.Fatal("due with no Console tab")
	}
}
