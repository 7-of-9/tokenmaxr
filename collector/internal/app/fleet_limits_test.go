package app

import (
	"strings"
	"testing"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/dash"
	"github.com/7-of-9/tokenmaxr/collector/internal/ghpub"
	"github.com/7-of-9/tokenmaxr/collector/internal/tray"
)

// The server's rows join the owner files as their newest readings: a row
// the server holds as new or newer is left out of the owner file, an older
// one is kept beside it, and another machine's reader state comes from the
// server as of its last upload.
func TestWithServerRows(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	owners := []fleetOwner{{Label: "MINI", Rows: []ghpub.OwnerRow{
		{ID: "r1", Provider: "anthropic", Source: "claude-code", Acct: "a_1", Window: "resets", Scope: "reader", Detail: "MINI", Status: "window-open", ObservedAt: at(-time.Hour)},
		{ID: "r2", Provider: "anthropic", Source: "claude-code", Acct: "a_1", Window: "week", ObservedAt: at(-time.Minute)},
	}}}
	server := []dash.Row{
		{ID: "r1", Provider: "anthropic", Source: "claude-code", Acct: "a_1", Window: "resets", Scope: "reader", Detail: "MINI", Status: "ok", ObservedAt: at(-2 * time.Minute)},
		{ID: "r2", Provider: "anthropic", Source: "claude-code", Acct: "a_1", Window: "week", ObservedAt: at(-time.Hour)},
	}
	got := withServerRows(owners, server)
	if len(got) != 2 || len(got[0].Rows) != 1 || got[0].Rows[0].ID != "r2" || len(got[1].Rows) != 2 {
		t.Fatalf("owners %+v", got)
	}
	if got := withServerRows(owners, nil); len(got) != 1 || len(got[0].Rows) != 2 {
		t.Fatalf("no server rows changed the owners: %+v", got)
	}
	accts := webAccounts(withServerRows(owners, server), nil, map[string]string{"a_1": "one@example.com"}, "HERE-PC", now)
	if len(accts) != 1 || accts[0].Says() != "signed in on MINI" {
		t.Fatalf("accounts %+v", accts)
	}
}

// The lines go on the Claude account of the same hash; the other
// providers' accounts are listed under theirs, in the page's order.
func TestAccountLines(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	f := func(v float64) *float64 { return &v }
	reset := now.Add(48 * time.Hour).Format(time.RFC3339)
	obs := now.Add(-time.Minute).Format(time.RFC3339)
	rows := []dash.Row{
		{ID: "c1", Provider: "anthropic", Source: "claude-code", Acct: "a_1", AcctQ: "recorded", Plan: "Max 20x", Window: "week", Label: "one@example.com", UsedPercent: f(10), ResetsAt: &reset, ObservedAt: obs, Status: "ok", OrgKind: "personal", Org: "o_1"},
		{ID: "x1", Provider: "openai", Source: "codex", Acct: "a_9", AcctQ: "recorded", Plan: "Pro", Window: "week", Label: "nine@example.com", UsedPercent: f(80), ResetsAt: &reset, ObservedAt: obs, Status: "ok", QuotaSource: "account-api"},
		{ID: "x2", Provider: "openai", Source: "codex", Acct: "a_8", AcctQ: "recorded", Plan: "Plus", Window: "week", Label: "eight@example.com", UsedPercent: f(20), ResetsAt: &reset, ObservedAt: obs, Status: "ok", QuotaSource: "account-api"},
	}
	web := []webAccount{{Acct: "a_1", Email: "one@example.com"}, {Acct: "a_2", Email: "two@example.com"}}
	claude, others := accountLines(web, rows, now)
	if len(claude) != 2 || len(claude[0]) != 1 || len(claude[1]) != 0 {
		t.Fatalf("claude lines %+v", claude)
	}
	// The date is in the machine's own zone; the figures are fixed.
	if got, want := tray.ChipText(claude[0][0].Top), "Max 20x · 90% left this week · resets in 2d 0h 0m · "; !strings.HasPrefix(got, want) {
		t.Errorf("claude line %q, want it to start %q", got, want)
	}
	if len(others) != 1 || others[0].Provider != "openai" || others[0].Name != "Codex" || len(others[0].Accounts) != 2 {
		t.Fatalf("others %+v", others)
	}
	// Most available first, as the page orders them.
	if others[0].Accounts[0].Name != "eight@example.com" || others[0].Accounts[1].Name != "nine@example.com" {
		t.Errorf("order %q, %q", others[0].Accounts[0].Name, others[0].Accounts[1].Name)
	}
}
