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

// claudeSignInHome sets up the owner's Chrome here as read: claude.ai
// signed in, holding two kinds of reset, and the Console as another account.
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
	put(paths.MainChrome(home), `{"web":"ok","account":"acct-1","email":"owner@example.com","orgs":["org-1"],"console":"ok","consoleAccount":"acct-2","consoleEmail":"work@example.org","attemptAt":"`+at+`","readAt":"`+at+`","retired":"`+at+`"}`)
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
	c := v.Claude
	if c.Web != "owner@example.com" || c.Console != "work@example.org" || c.Resets != "2 Fable, 1 Weekly" || c.ReadAt == "" || c.Chrome == "" {
		t.Fatalf("Chrome here: %+v", c)
	}
	// An unknown action is refused; a plain GET of an action too (the
	// page's POST rule).
	if code, _ := postJSON(t, base, "api/claude/remove", map[string]int{"Slot": 2}); code == http.StatusOK {
		t.Fatal("a profile action still answers")
	}
	if res, err := http.Get(base + "api/claude/web"); err != nil || res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET of an action: %v %v", res.StatusCode, err)
	}
}

// Opt-in: serve the page on a fixed Chrome reading for a screenshot.
// D0M1_SETTINGS_SHOW=1 go test -run SettingsClaudeShow (prints the address, serves for a minute)
func TestSettingsClaudeShow(t *testing.T) {
	if os.Getenv("D0M1_SETTINGS_SHOW") != "1" {
		t.Skip("set D0M1_SETTINGS_SHOW=1")
	}
	a := &App{Home: claudeSignInHome(t, time.Now().UTC()), Log: logx.Discard(), Now: time.Now, Version: "0.4.59"}
	_, base := settingsPage(t, a, nil)
	os.WriteFile(os.Getenv("D0M1_SETTINGS_URL_FILE"), []byte(base), 0o600)
	time.Sleep(60 * time.Second)
}
