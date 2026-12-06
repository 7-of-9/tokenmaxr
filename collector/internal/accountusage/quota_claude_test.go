package accountusage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Claude Code's get_usage answer, as Claude Code 2.x sends it (cut down).
const claudeUsageLine = `{"type":"control_response","response":{"subtype":"success","request_id":"d0m1-usage","response":{
  "session":{"total_cost_usd":0},"subscription_type":"max","rate_limits_available":true,
  "rate_limits":{"five_hour":null,"seven_day":{"utilization":3,"utilization_precise":2.9,"resets_at":"2026-12-12T11:00:00.517400+00:00"},
    "limits":[{"kind":"weekly_all","group":"weekly","percent":3,"resets_at":"2026-12-12T11:00:00.517400+00:00","scope":null,"is_active":true,"percent_precise":2.9},
      {"kind":"weekly_scoped","group":"weekly","percent":3,"resets_at":"2026-12-12T10:59:59.517545+00:00","scope":{"model":{"id":null,"display_name":"Fable"},"surface":null},"is_active":false,"percent_precise":2.5}]},
  "behaviors":null}}}`

func TestClaudeReadingOf(t *testing.T) {
	at := time.Date(2026, 12, 6, 4, 8, 20, 0, time.UTC)
	r, err := claudeReadingOf([]byte(claudeUsageLine), "acct-1", "org-1", at)
	if err != nil {
		t.Fatal(err)
	}
	if r.Schema != 1 || r.FetchedAtMs != at.UnixMilli() || r.AccountUUID != "acct-1" || r.OrgUUID != "org-1" {
		t.Fatalf("reading %+v", r)
	}
	var u struct {
		Limits []struct {
			Kind           string  `json:"kind"`
			PercentPrecise float64 `json:"percent_precise"`
		} `json:"limits"`
	}
	if json.Unmarshal(r.Utilization, &u) != nil || len(u.Limits) != 2 || u.Limits[1].PercentPrecise != 2.5 {
		t.Fatalf("utilization %s", r.Utilization)
	}
	// No plan usage (an API-key login, or Claude could not say).
	for _, line := range []string{
		`{"type":"control_response","response":{"subtype":"success","response":{"rate_limits_available":false,"rate_limits":null}}}`,
		`{"type":"control_response","response":{"subtype":"success","response":{"rate_limits_available":true,"rate_limits":null}}}`,
		`{"type":"control_response","response":{"subtype":"success","response":{}}}`,
	} {
		if _, err := claudeReadingOf([]byte(line), "acct-1", "", at); !errors.Is(err, ErrNoClaudeUsage) {
			t.Errorf("%s: %v", line, err)
		}
	}
	if _, err := claudeReadingOf([]byte("not json"), "acct-1", "", at); err == nil || errors.Is(err, ErrNoClaudeUsage) {
		t.Errorf("unreadable: %v", err)
	}
}

func TestClaudeLoginIDs(t *testing.T) {
	home := t.TempDir()
	if a, o := claudeLoginIDs(home); a != "" || o != "" {
		t.Fatalf("no file: %q %q", a, o)
	}
	os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"oauthAccount":{"accountUuid":"acct-1","organizationUuid":"org-1","emailAddress":"person@example.com"}}`), 0o600)
	if a, o := claudeLoginIDs(home); a != "acct-1" || o != "org-1" {
		t.Fatalf("login %q %q", a, o)
	}
}
