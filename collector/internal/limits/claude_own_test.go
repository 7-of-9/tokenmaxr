package limits

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/model"
	"github.com/7-of-9/tokenmaxr/collector/internal/sources"
)

func rfc(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// usage is a Claude usage answer (get_usage's rate_limits, also Claude Code's
// cache): the week and Fable meters, both resetting at resets.
func usage(week, weekPrecise, fable, fablePrecise float64, resets time.Time) string {
	return fmt.Sprintf(`{"seven_day": {"utilization": %v, "utilization_precise": %v, "resets_at": %q},
	  "limits": [
	    {"kind": "weekly_all", "percent": %v, "percent_precise": %v, "resets_at": %q},
	    {"kind": "weekly_scoped", "percent": %v, "percent_precise": %v, "resets_at": %q, "scope": {"model": {"display_name": "Fable"}}}]}`,
		week, weekPrecise, rfc(resets), week, weekPrecise, rfc(resets), fable, fablePrecise, rfc(resets))
}

type ownHome struct {
	t    *testing.T
	env  *sources.Env
	home string
}

func newOwnHome(t *testing.T) *ownHome {
	home := t.TempDir()
	return &ownHome{t: t, home: home, env: &sources.Env{Home: home, ClaudeQuota: filepath.Join(t.TempDir(), "claude-usage.json"),
		HashID: func(p, id string) string { return "a_" + id }}}
}

// login writes ~/.claude.json: the login acct-1 in org-1, and a cache when
// cacheAcct is set.
func (h *ownHome) login(cacheAcct string, cacheAt time.Time, cache string) {
	body := `{"oauthAccount": {"accountUuid": "acct-1", "organizationUuid": "org-1", "organizationName": "Example Org", "organizationType": "claude_max", "planDisplayName": "Ultra", "emailAddress": "person@example.com"}`
	if cacheAcct != "" {
		body += fmt.Sprintf(`, "cachedUsageUtilization": {"fetchedAtMs": %d, "accountUuid": %q, "utilization": %s}`, cacheAt.UnixMilli(), cacheAcct, cache)
	}
	if err := os.WriteFile(filepath.Join(h.home, ".claude.json"), []byte(body+"}"), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

// own writes the collector's own reading.
func (h *ownHome) own(acct, org string, at time.Time, u string) {
	body := fmt.Sprintf(`{"schema": 1, "fetchedAtMs": %d, "accountUuid": %q, "organizationUuid": %q, "utilization": %s}`, at.UnixMilli(), acct, org, u)
	if err := os.WriteFile(h.env.ClaudeQuota, []byte(body), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

// meters are the week meters by account and scope.
func (h *ownHome) meters() map[string]model.LimitSnapshot {
	by := map[string]model.LimitSnapshot{}
	for _, s := range Collect(h.env) {
		if s.Window == "week" {
			by[s.Acct+"/"+s.Scope] = s
		}
	}
	return by
}

func used(s model.LimitSnapshot) float64 {
	if s.UsedPercent == nil {
		return -1
	}
	return *s.UsedPercent
}

// Claude's figures to one decimal are kept; the whole ones round them up.
func TestClaudePrecisePercent(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	h := newOwnHome(t)
	h.login("acct-1", now.Add(-time.Minute), usage(26, 25.4, 48, 47.6, now.Add(5*24*time.Hour)))
	by := h.meters()
	if used(by["a_acct-1/"]) != 25.4 || used(by["a_acct-1/Fable"]) != 47.6 {
		t.Fatalf("week %v, Fable %v", used(by["a_acct-1/"]), used(by["a_acct-1/Fable"]))
	}
	// A one-decimal figure that does not agree with the whole one is not used.
	h.login("acct-1", now.Add(-time.Minute), usage(26, 61, 48, -3, now.Add(5*24*time.Hour)))
	if by := h.meters(); used(by["a_acct-1/"]) != 26 || used(by["a_acct-1/Fable"]) != 48 {
		t.Fatalf("week %v, Fable %v", used(by["a_acct-1/"]), used(by["a_acct-1/Fable"]))
	}
	// Older caches: the windows' own figures.
	h.login("acct-1", now.Add(-time.Minute), fmt.Sprintf(`{"seven_day": {"utilization": 26, "utilization_precise": 25.4, "resets_at": %q}}`, rfc(now.Add(24*time.Hour))))
	if by := h.meters(); used(by["a_acct-1/"]) != 25.4 {
		t.Fatalf("old cache week %v", used(by["a_acct-1/"]))
	}
}

// The collector's own reading is the login's meters, with its plan and
// organisation; a newer cache stands only if its weekly window is the same
// account's.
func TestClaudeOwnReading(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	week := now.Add(5 * 24 * time.Hour)
	h := newOwnHome(t)
	h.own("acct-1", "org-1", now.Add(-2*time.Minute), usage(26, 25.4, 48, 47.6, week))
	h.login("acct-1", now.Add(-3*time.Minute), usage(25, 24.8, 47, 46.1, week))
	by := h.meters()
	s := by["a_acct-1/Fable"]
	if used(s) != 47.6 || !s.ObservedAt.Equal(now.Add(-2*time.Minute)) || s.Plan != "Ultra" || s.Name != "Example Org" || s.Org != "a_org|org-1" || s.Label != "person@example.com" {
		t.Fatalf("own reading %+v", s)
	}

	// Seen 2026-12-06: a session still on another account (Fable at 100%, its
	// week resetting seven hours earlier) wrote its meters under this login.
	h.login("acct-1", now.Add(-time.Minute), usage(67, 67, 100, 100, week.Add(-7*time.Hour)))
	if by := h.meters(); used(by["a_acct-1/Fable"]) != 47.6 || used(by["a_acct-1/"]) != 25.4 {
		t.Fatalf("another account's cache was taken: %+v", by)
	}

	// The same account read again by any session: the newer reading.
	h.login("acct-1", now.Add(-time.Minute), usage(27, 26.2, 50, 49.3, week.Add(time.Second)))
	if s := h.meters()["a_acct-1/Fable"]; used(s) != 49.3 || !s.ObservedAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("newer cache of the same account %+v", s)
	}

	// The own reading's week has ended: a new window is no evidence of
	// another account.
	h.own("acct-1", "org-1", now.Add(-8*24*time.Hour), usage(90, 90, 90, 90, now.Add(-time.Hour)))
	h.login("acct-1", now.Add(-time.Minute), usage(3, 2.9, 2, 2.5, week.Add(-7*time.Hour)))
	if s := h.meters()["a_acct-1/Fable"]; used(s) != 2.5 {
		t.Fatalf("cache after the own reading's week %+v", s)
	}
}

// An own reading of an account that is no longer signed in keeps its own
// account and organisation; the login's plan and email are not put on it.
func TestClaudeOwnReadingOtherAccount(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	week := now.Add(5 * 24 * time.Hour)
	h := newOwnHome(t)
	h.own("acct-2", "org-2", now.Add(-2*time.Minute), usage(67, 66.8, 100, 100, week.Add(-7*time.Hour)))
	h.login("acct-1", now.Add(-time.Minute), usage(26, 25.4, 48, 47.6, week))
	by := h.meters()
	other, mine := by["a_acct-2/Fable"], by["a_acct-1/Fable"]
	if used(other) != 100 || other.Org != "a_org|org-2" || other.Plan != "" || other.Label != "" {
		t.Fatalf("the other account's own reading %+v", other)
	}
	if used(mine) != 47.6 || mine.Plan != "Ultra" || mine.Label != "person@example.com" {
		t.Fatalf("the login's cache %+v", mine)
	}
}
