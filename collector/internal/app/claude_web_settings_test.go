package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/logx"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
)

// claudeSignInHome sets up two Claude sign-ins without a browser: #1 read,
// holding two kinds of reset, #2 signed out.
func claudeSignInHome(t *testing.T, now time.Time) string {
	t.Helper()
	home := t.TempDir()
	cfg := store.DefaultConfig()
	if err := store.SaveConfig(home, cfg); err != nil {
		t.Fatal(err)
	}
	put := func(path, body string) {
		os.MkdirAll(filepath.Dir(path), 0o700)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	at := now.Add(-20 * time.Minute).Format(time.RFC3339)
	browser := paths.Browser(home)
	put(filepath.Join(browser, "claude", "tokenmaxr-browser.txt"), "chrome")
	put(filepath.Join(browser, "claude", "tokenmaxr-reader.json"), `{"accountUuid":"acct-1","email":"owner@example.com","organizations":["org-1"],"state":"ok","attemptAt":"`+at+`","readAt":"`+at+`"}`)
	put(filepath.Join(browser, "claude-2", "tokenmaxr-browser.txt"), "chrome")
	put(filepath.Join(browser, "claude-2", "tokenmaxr-reader.json"), `{"accountUuid":"acct-2","email":"work@example.org","state":"signed-out","attemptAt":"`+at+`"}`)
	put(filepath.Join(paths.ClaudeSite(home), "one.json"), `{"schema":1,"accountUuid":"acct-1","organizationUuid":"org-1","observedAt":"`+at+`","reader":"ok","attemptAt":"`+at+`","resets":[{"kind":"Fable","count":2},{"kind":"Weekly","count":1},{"kind":"Full","count":0}]}`)
	return home
}

func TestSettingsClaudeSignIns(t *testing.T) {
	now := time.Now().UTC()
	home := claudeSignInHome(t, now)
	a := &App{Home: home, Log: logx.Discard(), Now: time.Now, Version: "test"}
	_, base := settingsPage(t, a, nil)
	res, err := http.Get(base + "api/state")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var v settingsState
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
		t.Fatal(err)
	}
	ps := v.Claude.Profiles
	if len(ps) != 2 || ps[0].Slot != 1 || ps[0].Email != "owner@example.com" || ps[0].State != "ok" || ps[0].Resets != "2 Fable, 1 Weekly" ||
		ps[1].Slot != 2 || ps[1].State != "signed-out" || ps[1].Resets != "" {
		t.Fatalf("sign-ins: %+v", ps)
	}
	// Removing #2 deletes its profile; an unknown number is refused.
	if code, _ := postJSON(t, base, "api/claude/remove", map[string]int{"Slot": 2}); code != http.StatusOK {
		t.Fatalf("remove: %d", code)
	}
	if _, err := os.Stat(filepath.Join(paths.Browser(home), "claude-2")); !os.IsNotExist(err) {
		t.Fatalf("profile left after remove: %v", err)
	}
	if code, _ := postJSON(t, base, "api/claude/login", map[string]int{"Slot": 7}); code == http.StatusOK {
		t.Fatal("signed in a sign-in that does not exist")
	}
	// A plain GET of an action is refused (the page's POST rule).
	if res, err := http.Get(base + "api/claude/remove"); err != nil || res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET of an action: %v %v", res.StatusCode, err)
	}
}

// Opt-in: serve the page on a fixed set of sign-ins for a screenshot.
// D0M1_SETTINGS_SHOW=1 go test -run SettingsClaudeShow (prints the address, serves for a minute)
func TestSettingsClaudeShow(t *testing.T) {
	if os.Getenv("D0M1_SETTINGS_SHOW") != "1" {
		t.Skip("set D0M1_SETTINGS_SHOW=1")
	}
	a := &App{Home: claudeSignInHome(t, time.Now().UTC()), Log: logx.Discard(), Now: time.Now, Version: "0.4.35"}
	_, base := settingsPage(t, a, nil)
	os.WriteFile(os.Getenv("D0M1_SETTINGS_URL_FILE"), []byte(base), 0o600)
	time.Sleep(60 * time.Second)
}
