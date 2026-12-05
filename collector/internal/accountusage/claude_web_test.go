package accountusage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const webFixture = `{"five_hour":{"utilization":3},"seven_day":{"utilization":8},"cedar_ember":{"eligible":true,"ineligible_reason":null,"at_limit":false,"grants":[
 {"id":"g1","label":"Fable reset","resets_total":3,"resets_left":2,"starts_at":"2026-11-01T00:00:00Z","ends_at":"2027-03-09T00:00:00Z","clears":["seven_day_overage_included"],"paused":false},
 {"id":"g2","label":"Weekly reset","resets_total":1,"resets_left":1,"ends_at":"2026-12-11T02:00:00Z","clears":["seven_day","seven_day_overage_included"],"type":"weekly","paused":false},
 {"id":"g3","label":"Weekly reset","resets_total":1,"resets_left":1,"ends_at":"2026-12-20T02:00:00Z","clears":["seven_day"],"paused":false},
 {"id":"g4","label":"Old","resets_total":1,"resets_left":1,"ends_at":"2026-11-30T00:00:00Z","clears":["five_hour"],"type":"session"},
 {"id":"g5","label":"Paused","resets_total":1,"resets_left":1,"ends_at":"2027-01-01T00:00:00Z","clears":["five_hour"],"paused":true},
 {"id":"g6","label":"Spent","resets_total":2,"resets_left":0,"ends_at":"2027-01-01T00:00:00Z","clears":["five_hour","seven_day"],"type":"full"}]}}`

func TestClaudeWebResets(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	got, ok := ClaudeWebResets([]byte(webFixture), now)
	if !ok || len(got) != 2 {
		t.Fatalf("resets: %v %+v", ok, got)
	}
	// One entry per kind; the expired, paused and spent grants are left out,
	// and the nearer expiry of the two weekly grants wins.
	if got[0].Kind != "Fable" || got[0].Count != 2 || got[0].ExpiresAt.Format(time.RFC3339) != "2027-03-09T00:00:00Z" {
		t.Fatalf("Fable: %+v", got[0])
	}
	if got[1].Kind != "Weekly" || got[1].Count != 2 || got[1].ExpiresAt.Format(time.RFC3339) != "2026-12-11T02:00:00Z" {
		t.Fatalf("Weekly: %+v", got[1])
	}
	for name, body := range map[string]string{
		"no block":    `{"seven_day":{}}`,
		"unavailable": `{"cedar_ember":{"eligible":false,"ineligible_reason":"unavailable","grants":[]}}`,
		"not json":    `<html>`,
		// Not asked for (?via=plan, or no cedar_ember query): not "none".
		"null block": `{"cedar_ember":null}`,
	} {
		if _, ok := ClaudeWebResets([]byte(body), now); ok {
			t.Fatalf("%s was taken as a reading", name)
		}
	}
	for name, body := range map[string]string{
		"no grants": `{"cedar_ember":{"eligible":false,"ineligible_reason":"no_grant","grants":[]}}`,
	} {
		if got, ok := ClaudeWebResets([]byte(body), now); !ok || len(got) != 0 {
			t.Fatalf("%s: %v %+v", name, ok, got)
		}
	}
}

func TestKeepZeroKindsAndAccount(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	exp := now.Add(48 * time.Hour)
	old := now.Add(-25 * time.Hour)
	prev := &ClaudeWebReading{Resets: []ClaudeReset{{Kind: "Fable", Count: 3, ExpiresAt: &exp}, {Kind: "Weekly", Count: 1, ExpiresAt: &exp}, {Kind: "Full", ZeroSince: &old}}}
	got := keepZeroKinds(prev, []ClaudeReset{{Kind: "Fable", Count: 2, ExpiresAt: &exp}}, now)
	// Weekly was used: kept as none left. Full has said so for over a day: dropped.
	if len(got) != 2 || got[0].Kind != "Fable" || got[0].Count != 2 || got[1].Kind != "Weekly" || got[1].Count != 0 || !got[1].ZeroSince.Equal(now) {
		t.Fatalf("kept: %+v", got)
	}
	var record any
	json.Unmarshal([]byte(`{"memberships":[{"organization":{"uuid":"org-1","name":"x"}}],"account":{"uuid":"acct-1","email_address":"Person@Example.com"}}`), &record)
	if u, e := accountIn(record); u != "acct-1" || e != "Person@Example.com" {
		t.Fatalf("account: %q %q", u, e)
	}
	json.Unmarshal([]byte(`{"uuid":"acct-2","email_address":"a@example.com","memberships":[]}`), &record)
	if u, _ := accountIn(record); u != "acct-2" {
		t.Fatalf("top-level account: %q", u)
	}
	json.Unmarshal([]byte(`{"error":"nope"}`), &record)
	if u, _ := accountIn(record); u != "" {
		t.Fatalf("an account out of nothing: %q", u)
	}
}

// A real browser against a local stand-in for the website: opt-in, since it
// starts the installed Chrome or Edge. D0M1_BROWSER_TEST=1 go test -run ClaudeWebBrowser
func TestClaudeWebBrowser(t *testing.T) {
	if os.Getenv("D0M1_BROWSER_TEST") != "1" {
		t.Skip("set D0M1_BROWSER_TEST=1 to start a real browser")
	}
	const org, team, api = "11111111-2222-3333-4444-555555555555", "66666666-2222-3333-4444-555555555555", "77777777-2222-3333-4444-555555555555"
	signedIn := true
	mux := http.NewServeMux()
	mux.HandleFunc("/settings/usage", func(w http.ResponseWriter, r *http.Request) {
		if !signedIn {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<!doctype html><title>usage</title><script>setTimeout(() => fetch('/api/organizations/%s/usage?x=1'), 300)</script>`, org)
	})
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>sign in</title>`)
	})
	usage := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("x") != "1" {
				http.Error(w, "the page's own query was not kept", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, body)
		}
	}
	mux.HandleFunc("/api/organizations/"+org+"/usage", usage(webFixture))
	mux.HandleFunc("/api/organizations/"+team+"/usage", usage(`{"cedar_ember":{"eligible":true,"grants":[{"resets_left":4,"ends_at":"2027-01-01T00:00:00Z","clears":["seven_day"],"type":"weekly"}]}}`))
	mux.HandleFunc("/api/organizations/"+api+"/usage", usage(`{"error":"not a Claude plan"}`))
	mux.HandleFunc("/api/account", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"uuid":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","email_address":"person@example.com","memberships":[{"organization":{"uuid":%q}},{"organization":{"uuid":%q}},{"organization":{"uuid":%q}}]}`, org, team, api)
	})
	site := httptest.NewServer(mux)
	defer site.Close()
	old := claudeWebBase
	claudeWebBase = site.URL
	defer func() { claudeWebBase = old }()

	browser, out := filepath.Join(t.TempDir(), "browser"), filepath.Join(t.TempDir(), "out")
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := RefreshClaudeWebAll(ctx, browser, out, now); !errors.Is(err, ErrNoWebSignIn) {
		t.Fatalf("no profile set up: %v", err)
	}
	exe := FindBrowser(filepath.Join(browser, "claude"))
	if exe == "" {
		t.Skip("no browser installed")
	}
	// Two profiles, set up as `claude-web add` would, without its window.
	for _, name := range []string{"claude", "claude-2"} {
		dir := filepath.Join(browser, name)
		os.MkdirAll(dir, 0o700)
		os.WriteFile(filepath.Join(dir, browserFile), []byte(exe+"\n"), 0o600)
	}
	if ps := ClaudeProfiles(browser); len(ps) != 2 || ps[0].Slot != 1 || ps[1].Slot != 2 {
		t.Fatalf("profiles: %+v", ps)
	}

	start := time.Now()
	if err := RefreshClaudeWebAll(ctx, browser, out, now); err != nil {
		t.Fatalf("round: %v", err)
	}
	t.Logf("two profiles read in %s with %s", time.Since(start).Round(100*time.Millisecond), filepath.Base(exe))
	byOrg := map[string]ClaudeWebReading{}
	for _, r := range ReadClaudeWeb(out) {
		byOrg[r.OrgUUID] = r
	}
	if len(byOrg) != 2 || byOrg[org].Email != "person@example.com" || len(byOrg[org].Resets) != 2 || byOrg[org].Resets[0].Kind != "Fable" ||
		byOrg[team].Resets[0].Count != 4 || byOrg[team].Reader != ReaderOK {
		t.Fatalf("readings: %+v", byOrg)
	}
	p1, _ := ClaudeProfileFor(browser, 1)
	if p1.Email != "person@example.com" || p1.State != ReaderOK || len(p1.Orgs) != 2 || !p1.ReadAt.Equal(now) {
		t.Fatalf("profile record: %+v", p1)
	}
	// Not due again within the hour.
	if err := RefreshClaudeWebAll(ctx, browser, out, now.Add(30*time.Minute)); !errors.Is(err, ErrNothingDue) {
		t.Fatalf("read again within the hour: %v", err)
	}

	// Signed out: the round says which sign-in, and the kept readings say
	// so without losing what they found.
	signedIn = false
	err := RefreshClaudeWebAll(ctx, browser, out, now.Add(time.Hour))
	if err == nil || !strings.Contains(err.Error(), "#1 (person@example.com) signed out") {
		t.Fatalf("signed out: %v", err)
	}
	for _, r := range ReadClaudeWeb(out) {
		if r.Reader != ReaderSignedOut || !r.ObservedAt.Equal(now) || !r.AttemptAt.Equal(now.Add(time.Hour)) || len(r.Resets) == 0 {
			t.Fatalf("a signed-out reading: %+v", r)
		}
	}
	// Removing one profile leaves the account read by the other; removing
	// both says the account is read here no more.
	if err := RemoveClaudeProfile(browser, out, 2, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if r := ReadClaudeWeb(out)[0]; r.Reader != ReaderSignedOut {
		t.Fatalf("removed while another profile reads it: %+v", r)
	}
	if err := RemoveClaudeProfile(browser, out, 1, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, r := range ReadClaudeWeb(out) {
		if r.Reader != ReaderRemoved {
			t.Fatalf("after the last profile went: %+v", r)
		}
	}
	if len(ClaudeProfiles(browser)) != 0 {
		t.Fatal("profiles left after removing both")
	}
}
