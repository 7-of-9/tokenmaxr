package accountusage

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A tab is signed in once it is on claude.ai past the sign-in pages.
func TestSignedInPage(t *testing.T) {
	base, _ := url.Parse(claudeWebBase)
	for raw, want := range map[string]bool{
		claudeWebBase + "/new":                   true,
		claudeWebBase + "/settings/usage":        true,
		claudeWebBase + "/chat/abc":              true,
		claudeWebBase + "/":                      false,
		claudeWebBase:                            false,
		claudeWebBase + "/login":                 false,
		claudeWebBase + "/login?returnTo=%2Fnew": false,
		claudeWebBase + "/magic-link#x":          false,
		claudeWebBase + "/onboarding":            false,
		"https://accounts.google.com/o/oauth2":   false,
		"file:///C:/profile/sign-in.html":        false,
		"http://claude.ai/new":                   false,
	} {
		if got := signedInPage(raw, base); got != want {
			t.Errorf("%s: %v, want %v", raw, got, want)
		}
	}
	if !browserCheck(windowTab{Title: "Just a moment..."}) || browserCheck(windowTab{Title: "Claude"}) {
		t.Error("browser check")
	}
}

// The open window's tabs come from its port file; a window still signing in
// (or with no port) is not read and nothing is recorded.
func TestOpenWindowNotYet(t *testing.T) {
	profile := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := openWindowTabs(ctx, profile); !errors.Is(err, ErrWebNotYet) {
		t.Fatalf("no port file: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/list" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`[{"type":"page","url":"` + claudeWebBase + `/login","title":"Claude","webSocketDebuggerUrl":"ws://127.0.0.1/devtools/page/1"},
			{"type":"page","url":"` + claudeWebBase + `/new","title":"Just a moment...","webSocketDebuggerUrl":"ws://127.0.0.1/devtools/page/2"},
			{"type":"service_worker","url":"` + claudeWebBase + `/sw.js","webSocketDebuggerUrl":"ws://127.0.0.1/devtools/page/3"}]`))
	}))
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	if err := os.WriteFile(filepath.Join(profile, devToolsPortFile), []byte(port+"\n/devtools/browser/x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tabs, err := openWindowTabs(ctx, profile)
	if err != nil || len(tabs) != 3 {
		t.Fatalf("tabs %+v, %v", tabs, err)
	}
	if _, err := visitOpenWindow(ctx, profile); !errors.Is(err, ErrWebNotYet) {
		t.Fatalf("a tab on the sign-in page and one on a browser check: %v", err)
	}
	// A reading that is not tried leaves the profile's record as it was.
	writeReader(profile, ClaudeReader{State: ReaderOK, Email: "one@example.com"})
	out := t.TempDir()
	if _, err := refreshClaudeWeb(ctx, profile, out, time.Now(), visitOpenWindow, false); !errors.Is(err, ErrWebNotYet) {
		t.Fatalf("refresh: %v", err)
	}
	if r := readReader(profile); r.State != ReaderOK || !r.AttemptAt.IsZero() {
		t.Fatalf("record changed: %+v", r)
	}
	// A failure is not recorded either, when asked not to.
	failing := func(context.Context, string) (*claudeSite, error) { return nil, errors.New("the usage did not load") }
	if _, err := refreshClaudeWeb(ctx, profile, out, time.Now(), failing, false); err == nil {
		t.Fatal("no error")
	}
	if r := readReader(profile); r.State != ReaderOK || !r.AttemptAt.IsZero() {
		t.Fatalf("failure recorded: %+v", r)
	}
}

// The sign-in and usage windows open with a local debugging port.
func TestSignInArgsHavePort(t *testing.T) {
	args := signInArgs("C:/profile", "about:blank", false)
	if args[0] != "--remote-debugging-port=0" {
		t.Fatalf("args %q", args)
	}
	for _, a := range args {
		if strings.HasPrefix(a, "--remote-allow-origins") {
			t.Fatalf("web pages may connect: %q", args)
		}
	}
}

// The billing page's answer: the monthly credit of a linked Console
// organisation, in cents, with the next grant.
func TestClaudeWebCredit(t *testing.T) {
	linked := `{"status":"linked","link":{"console_org":{"id":"c0ffee00-0000-4000-8000-000000000001","name":"ACME"},"linked_at":"2026-11-01T07:33:08Z"},
		"monthly_credit_usd":"200.00","team_pool":null,"next_grant_at":"2026-12-15T07:40:14Z","grant_due":false,
		"granted_total_usd":"400.00","grant_count":2,"last_grant":{"period_start":"2026-11-14","grant_kind":"cycle","amount_usd":"200.00"}}`
	c := ClaudeWebCredit([]byte(linked))
	if c == nil || c.Monthly != 20000 || c.Currency != "USD" || c.NextGrantAt == nil || !c.NextGrantAt.Equal(time.Date(2026, 12, 15, 7, 40, 14, 0, time.UTC)) {
		t.Fatalf("linked: %+v", c)
	}
	if c := ClaudeWebCredit([]byte(`{"status":"linked","monthly_credit_usd":"12.345"}`)); c == nil || c.Monthly != 1235 || c.NextGrantAt != nil {
		t.Fatalf("cents: %+v", c)
	}
	for _, body := range []string{
		``, `not json`, `{"status":"unlinked","monthly_credit_usd":null}`, `{"status":"unlinked"}`,
		`{"status":"linked","monthly_credit_usd":null}`, `{"status":"linked","monthly_credit_usd":"0.00"}`,
		`{"status":"linked","monthly_credit_usd":"-5"}`, `{"status":"linked","monthly_credit_usd":"lots"}`,
		`{"status":"linked","monthly_credit_usd":"99999999"}`,
	} {
		if c := ClaudeWebCredit([]byte(body)); c != nil {
			t.Errorf("%s: %+v, want none", body, c)
		}
	}
}

// A reading in an open tab asks, as the page would, whose account it is,
// each organisation's usage (those with a reset list kept) and each one's
// monthly credit; organisations already read are not asked again.
func TestAccountPages(t *testing.T) {
	const orgA, orgB = "0a0a0a0a-0000-4000-8000-00000000000a", "0b0b0b0b-0000-4000-8000-00000000000b"
	answers := map[string]string{
		"/api/account": `{"account":{"uuid":"acct-1","email_address":"person@example.com"},"memberships":[{"organization":{"uuid":"` + orgA + `"}},{"organization":{"uuid":"` + orgB + `"}}]}`,
		"/api/organizations/" + orgA + "/usage": webFixture,
		"/api/organizations/" + orgB + "/usage": `{"five_hour":null}`,
		claudeCreditPath + "?include_candidates=false&organization_uuid=" + orgA: `{"status":"linked","monthly_credit_usd":"200.00"}`,
	}
	var asked []string
	evaluate := func(expression string) (string, error) {
		var path string
		if err := json.NewDecoder(strings.NewReader(strings.TrimPrefix(expression, "fetch("))).Decode(&path); err != nil {
			t.Fatalf("not a fetch: %s", expression)
		}
		asked = append(asked, path)
		return answers[path], nil
	}
	site, err := accountPages(evaluate, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if site.account != "acct-1" || site.email != "person@example.com" || len(site.pages) != 1 || site.pages[0].org != orgA ||
		ClaudeWebCredit(site.pages[0].credit) == nil || ClaudeWebCredit(site.pages[0].credit).Monthly != 20000 {
		t.Fatalf("site %+v", site)
	}
	if len(asked) != 4 {
		t.Fatalf("asked %q", asked)
	}

	// The usage page's own organisation is not asked again; the page's
	// query goes on the others.
	asked = nil
	answers["/api/organizations/"+orgB+"/usage?x=1"] = webFixture
	site, err = accountPages(evaluate, []claudeOrgPage{{org: orgA, body: []byte(webFixture)}}, "x=1")
	if err != nil || len(site.pages) != 2 || site.pages[1].org != orgB {
		t.Fatalf("site %+v, %v", site, err)
	}
	for _, p := range asked {
		if p == "/api/organizations/"+orgA+"/usage" {
			t.Fatalf("asked again for the page's own organisation: %q", asked)
		}
	}

	// Signed out (no account record), or no organisation with a list: no
	// reading.
	if _, err := accountPages(func(string) (string, error) { return "", nil }, nil, ""); err == nil {
		t.Fatal("a reading without an account")
	}
	delete(answers, "/api/organizations/"+orgA+"/usage")
	if _, err := accountPages(evaluate, nil, ""); err == nil {
		t.Fatal("a reading without a reset list")
	}
}

// An open window is read once it is signed in after it was opened, then
// every minute; ten minutes after a failure.
func TestWindowDue(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		p    ClaudeProfile
		want bool
	}{
		{"closed", ClaudeProfile{ClaudeReader: ClaudeReader{SignInAt: now, AttemptAt: now.Add(-time.Hour)}}, false},
		{"just opened", ClaudeProfile{InUse: true, ClaudeReader: ClaudeReader{SignInAt: now.Add(-time.Minute), AttemptAt: now.Add(-2 * time.Hour)}}, true},
		{"never read", ClaudeProfile{InUse: true}, true},
		{"read 30 seconds ago", ClaudeProfile{InUse: true, ClaudeReader: ClaudeReader{State: ReaderOK, SignInAt: now.Add(-time.Hour), AttemptAt: now.Add(-30 * time.Second)}}, false},
		{"read a minute ago", ClaudeProfile{InUse: true, ClaudeReader: ClaudeReader{State: ReaderOK, SignInAt: now.Add(-2 * time.Hour), AttemptAt: now.Add(-time.Minute)}}, true},
		{"failed 5 minutes ago", ClaudeProfile{InUse: true, ClaudeReader: ClaudeReader{State: "error", SignInAt: now.Add(-2 * time.Hour), AttemptAt: now.Add(-5 * time.Minute)}}, false},
		{"failed 11 minutes ago", ClaudeProfile{InUse: true, ClaudeReader: ClaudeReader{State: "error", SignInAt: now.Add(-2 * time.Hour), AttemptAt: now.Add(-11 * time.Minute)}}, true},
	} {
		if got := c.p.WindowDue(now); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A Console sign-in in a window already open replaces the Console sign-in
// tabs it was given before, and only those.
func TestStaleSignInTabs(t *testing.T) {
	profile := t.TempDir()
	front := "file:///C:/p/claude-1/" + consolePageFile
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"id":"1","type":"page","url":"` + claudeWebBase + `/new#settings/usage"},
			{"id":"2","type":"page","url":"` + claudeConsoleBase + `/login"},
			{"id":"3","type":"iframe","url":"https://newassets.hcaptcha.com/captcha/v1/x/static/hcaptcha.html"},
			{"id":"4","type":"page","url":"` + front + `"},
			{"id":"5","type":"page","url":"` + claudeConsoleBase + `/dashboard"},
			{"id":"6","type":"page","url":"` + claudeConsoleBase + `/magic-link?x=1"},
			{"id":"7","type":"page","url":"` + claudeWebBase + `/login"}]`))
	}))
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	if err := os.WriteFile(filepath.Join(profile, devToolsPortFile), []byte(port+"\n/devtools/browser/x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(staleSignInTabs(profile, []string{front}), ","); got != "2,4,6" {
		t.Fatalf("closed %s, want 2,4,6", got)
	}
}

// The Console sign-in page says which sign-in is missing and as whom.
func TestConsoleSignInPage(t *testing.T) {
	here := consoleSignInPage("a@example.com", 3, true)
	for _, want := range []string{"Sign in to the Claude Console as", "a@example.com", "claude.ai is signed in here", "#3",
		"Copy the address and open the Console sign-in", claudeConsoleBase + "/login", "Continue with Google"} {
		if !strings.Contains(here, want) {
			t.Errorf("page for an account read here lacks %q", want)
		}
	}
	apple := consoleSignInPage("x1@privaterelay.appleid.com", 1, false)
	if !strings.Contains(apple, "Apple forwards it") || strings.Contains(apple, "Continue with Google") || strings.Contains(apple, "claude.ai is signed in here") {
		t.Error("page for an Apple account read elsewhere")
	}
	if s := consoleSignInPage(`<b>@example.com`, 1, true); strings.Contains(s, "<b>") {
		t.Error("the address is not escaped")
	}
	if s := consoleSignInPage("", 1, true); !strings.Contains(s, "Open the Console sign-in") || strings.Contains(s, "Copy the address") {
		t.Error("page with no address")
	}
}
