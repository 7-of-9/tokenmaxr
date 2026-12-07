package limits

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/accountusage"
	"github.com/7-of-9/tokenmaxr/collector/internal/model"
	"github.com/7-of-9/tokenmaxr/collector/internal/sources"
)

func TestClaudeCache(t *testing.T) {
	home := t.TempDir()
	body := `{
	  "oauthAccount": {"accountUuid": "acct-1", "organizationName": "Example Org", "organizationRateLimitTier": "default_claude_max_20x", "emailAddress": "person@example.com"},
	  "cachedUsageUtilization": {
	    "fetchedAtMs": 1790734254355,
	    "accountUuid": "acct-1",
	    "utilization": {
	      "extra_usage": {"is_enabled": false, "utilization": 0, "disabled_reason": "out_of_credits"},
	      "limits": [
	        {"kind": "session", "percent": 3, "resets_at": "2026-09-30T06:50:00Z", "is_active": false},
	        {"kind": "weekly_all", "percent": 60, "resets_at": "2026-10-06T15:00:00Z", "is_active": true},
	        {"kind": "weekly_scoped", "percent": 53, "resets_at": "2026-10-06T15:00:00Z", "is_active": false, "scope": {"model": {"display_name": "Fable"}}}
	      ]
	    }
	  }
	}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	env := &sources.Env{Home: home, HashID: func(p, id string) string {
		if id == "acct-1" && p == model.ProviderAnthropic {
			return "a_1111111111111111"
		}
		return ""
	}}
	got := Collect(env)
	if len(got) != 4 {
		t.Fatalf("snapshots %d: %+v", len(got), got)
	}
	by := map[string]model.LimitSnapshot{}
	for _, s := range got {
		by[s.Window+"/"+s.Scope] = s
	}
	week := by["week/"]
	if week.Plan != "Max (20x)" || week.Name != "Example Org" || week.Label != "person@example.com" || week.Acct != "a_1111111111111111" || week.AcctQ != model.AcctRecorded {
		t.Fatalf("week identity %+v", week)
	}
	if week.UsedPercent == nil || *week.UsedPercent != 60 || week.Status != "ok" {
		t.Fatalf("week meter %+v", week)
	}
	if week.ResetsAt == nil || !week.ResetsAt.Equal(time.Date(2026, 10, 6, 15, 0, 0, 0, time.UTC)) {
		t.Fatalf("week reset %v", week.ResetsAt)
	}
	if by["session/"].Status != "ok" || *by["session/"].UsedPercent != 3 {
		t.Fatalf("session %+v", by["session/"])
	}
	if by["week/Fable"].Status != "ok" || *by["week/Fable"].UsedPercent != 53 {
		t.Fatalf("fable %+v", by["week/Fable"])
	}
	if by["extra/"].Status != "disabled" || by["extra/"].Detail != "out of credits" {
		t.Fatalf("extra %+v", by["extra/"])
	}
	for _, s := range got {
		if s.Name == "person@example.com" || s.Detail == "person@example.com" || s.Label != "person@example.com" {
			t.Fatalf("email belongs on label only: %+v", s)
		}
	}
}

func TestCodexTailAndDedupe(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".codex", "sessions", "2026", "09", "19")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := `{"timestamp":"2026-09-01T00:00:00Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"plan_type":"pro","primary":{"used_percent":90,"window_minutes":10080,"resets_at":1788300000}}}}` + "\n"
	meta := `{"timestamp":"2026-09-19T00:00:00Z","type":"session_meta","payload":{"id":"11111111-2222-3333-4444-555555555555","cwd":"/work"}}` + "\n"
	pad := stringsRepeat(300)
	newest := `{"timestamp":"2026-09-19T19:10:05Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"plan_type":"pro","limit_name":null,"primary":{"used_percent":15,"window_minutes":10080,"resets_at":1790318597},"secondary":null}}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "rollout-2026-09-19T19-10-05-11111111-2222-3333-4444-555555555555.jsonl"), []byte(meta+old+pad+newest), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := tailBytes
	tailBytes = 500
	t.Cleanup(func() { tailBytes = prev })
	env := &sources.Env{Home: home, Attribute: func(provider string, ts time.Time, sessionID string, hint sources.Hint) (string, string) {
		if sessionID == "" && hint.IsZero() {
			return "a_2222222222222222", model.AcctTimeline
		}
		return "", model.AcctUnknown
	}}
	got := Collect(env)
	if len(got) != 1 {
		t.Fatalf("snapshots %d: %+v", len(got), got)
	}
	s := got[0]
	if s.Window != "week" || s.Plan != "Pro" || s.Acct != "a_2222222222222222" || s.UsedPercent == nil || *s.UsedPercent != 15 {
		t.Fatalf("codex %+v", s)
	}
	if !s.ObservedAt.Equal(time.Date(2026, 9, 19, 19, 10, 5, 0, time.UTC)) {
		t.Fatalf("observed %s", s.ObservedAt)
	}
	older := s
	older.ObservedAt = s.ObservedAt.Add(-time.Hour)
	older.UsedPercent = pct(99)
	if out := Dedupe([]model.LimitSnapshot{older, s}); len(out) != 1 || *out[0].UsedPercent != 15 {
		t.Fatalf("dedupe kept %+v", out)
	}
}

func TestGrokPlanOnly(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".grok"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"payload":"{\"fetched_at\":\"2026-10-01T01:47:15Z\",\"identity\":\"abc\",\"settings\":{\"subscription_tier_display\":\"SuperGrok Heavy\"}}"}`
	if err := os.WriteFile(filepath.Join(home, ".grok", "settings_cache.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got := Collect(&sources.Env{Home: home, HashID: func(string, string) string { return "a_3333333333333333" }})
	if len(got) != 1 || got[0].Plan != "SuperGrok Heavy" || got[0].Window != "plan" || got[0].UsedPercent != nil || got[0].ResetsAt != nil {
		t.Fatalf("%+v", got)
	}
	if got[0].Acct != "a_3333333333333333" || got[0].AcctQ != model.AcctRecorded {
		t.Fatalf("acct %+v", got[0])
	}
}

func TestCollectThisHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip()
	}
	env := &sources.Env{
		Home: home,
		HashID: func(provider, id string) string {
			return model.AccountHash([]byte("limit-summary-only"), provider, id)
		},
	}
	got := Collect(env)
	if len(got) == 0 {
		t.Skip("no AI tool has written a usage meter on this machine (CI)")
	}
	for _, s := range got {
		pct := "—"
		if s.UsedPercent != nil {
			pct = fmt.Sprintf("%.4g%%", *s.UsedPercent)
		}
		reset := "—"
		if s.ResetsAt != nil {
			reset = s.ResetsAt.Format(time.RFC3339)
		}
		t.Logf("%s plan=%q name=%q window=%s scope=%q pct=%s status=%s detail=%q reset=%s observed=%s acctQ=%s",
			s.Source, s.Plan, s.Name, s.Window, s.Scope, pct, s.Status, s.Detail, reset, s.ObservedAt.Format(time.RFC3339), s.AcctQ)
	}
}

func stringsRepeat(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'x'
	}
	return string(b) + "\n"
}

func TestFingerprintIgnoresObservedAt(t *testing.T) {
	used := 40.0
	a := model.LimitSnapshot{ID: "x", Provider: "anthropic", Window: "week", UsedPercent: &used, ObservedAt: time.Now()}
	b := a
	b.ObservedAt = a.ObservedAt.Add(time.Hour)
	if Fingerprint(a) != Fingerprint(b) {
		t.Fatal("a re-read of the same meter must not be sent again")
	}
	more := 41.0
	b.UsedPercent = &more
	if Fingerprint(a) == Fingerprint(b) {
		t.Fatal("a moved meter must be sent")
	}
}

// Claude Code's own plan name wins (owner report 2026-11-02: "claude renamed
// Max to Ultra"), keeping the multiplier or seat detail a tier or seat adds
// to that same name; without one, the tier code, then the organisation.
func TestClaudePlanLabel(t *testing.T) {
	for _, c := range []struct{ display, tier, orgType, seat, want string }{
		{"Ultra", "default_claude_max_20x", "claude_max", "", "Ultra"},
		{"Max", "default_claude_max_20x", "claude_max", "", "Max (20x)"},
		{"Max", "default_claude_max_5x", "claude_max", "", "Max (5x)"},
		{"Pro", "default_claude_pro", "claude_pro", "", "Pro"},
		{"Team", "default_raven", "claude_team", "team_premium", "Team (Premium)"},
		{"Enterprise", "default_raven", "claude_enterprise", "", "Enterprise"},
		{"", "default_claude_max_20x", "claude_max", "", "Max (20x)"},
		{"", "default_raven", "claude_team", "standard", "Team (Standard)"},
		{"person@example.com", "default_claude_max_20x", "claude_max", "", "Max (20x)"},
		{"", "", "", "", ""},
	} {
		if got := claudePlanLabel(c.display, c.tier, c.orgType, c.seat); got != c.want {
			t.Errorf("%q/%s/%s/%s: %q, want %q", c.display, c.tier, c.orgType, c.seat, got, c.want)
		}
	}
}

// The display name reaches every snapshot of the login, meters and plan row.
func TestClaudeCacheDisplayName(t *testing.T) {
	home := t.TempDir()
	body := `{
	  "oauthAccount": {"accountUuid": "acct-1", "organizationName": "Example Org", "organizationRateLimitTier": "default_claude_max_20x", "organizationType": "claude_max", "planDisplayName": "Ultra", "emailAddress": "person@example.com"},
	  "cachedUsageUtilization": {"fetchedAtMs": 1790734254355, "accountUuid": "acct-1", "utilization": {"limits": [
	    {"kind": "weekly_all", "percent": 60, "resets_at": "2026-10-06T15:00:00Z"}]}}
	}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got := Collect(&sources.Env{Home: home, HashID: func(p, id string) string { return "a_" + id }})
	if len(got) == 0 {
		t.Fatal("no snapshots")
	}
	for _, s := range got {
		if s.Plan != "Ultra" {
			t.Fatalf("%s plan %q, want Ultra", s.Window, s.Plan)
		}
	}
}

// A Team or Enterprise seat's tier code names no plan; the organisation's
// type does (owner report 2026-10-09: "Plan unavailable" on a Team account).
func TestClaudePlanFromOrgType(t *testing.T) {
	for _, c := range []struct{ tier, orgType, seat, want string }{
		{"default_claude_max_20x", "claude_max", "", "Max (20x)"},
		{"default_raven", "claude_team", "team_premium", "Team (Premium)"},
		{"default_raven", "claude_team", "standard", "Team (Standard)"},
		{"default_raven", "claude_team", "", "Team"},
		{"default_raven", "claude_enterprise", "", "Enterprise"},
		{"default_raven", "", "", ""},
	} {
		got := claudePlan(c.tier)
		if got == "" {
			got = claudeOrgPlan(c.orgType, c.seat)
		}
		if got != c.want {
			t.Errorf("%s/%s/%s: %q, want %q", c.tier, c.orgType, c.seat, got, c.want)
		}
	}
}

// A Claude window at 100 is full only when Claude says it is locked: the percentage is a rounded estimate that
// reads 100 while Claude Code still answers (owner, 2026-11-03).
func TestClaudeFullNeedsLock(t *testing.T) {
	run := func(fiveHour string) map[string]model.LimitSnapshot {
		home := t.TempDir()
		body := `{
		  "oauthAccount": {"accountUuid": "acct-1", "organizationRateLimitTier": "default_claude_max_20x", "emailAddress": "person@example.com"},
		  "cachedUsageUtilization": {"fetchedAtMs": 1790734254355, "accountUuid": "acct-1", "utilization": {
		    "five_hour": ` + fiveHour + `,
		    "seven_day": {"utilization": 100, "resets_at": "2026-10-06T15:00:00+00:00", "locked_reason": null},
		    "limits": [
		      {"kind": "session", "percent": 100, "resets_at": "2026-09-30T06:50:00+00:00", "severity": "critical", "is_active": true},
		      {"kind": "weekly_all", "percent": 100, "resets_at": "2026-10-06T15:00:00+00:00", "is_active": false},
		      {"kind": "weekly_scoped", "percent": 100, "resets_at": "2026-10-06T15:00:00+00:00", "scope": {"model": {"display_name": "Fable"}}}
		    ]}}}`
		if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		env := &sources.Env{Home: home, HashID: func(p, id string) string { return "a_1111111111111111" }}
		by := map[string]model.LimitSnapshot{}
		for _, s := range Collect(env) {
			by[s.Window+"/"+s.Scope] = s
		}
		return by
	}
	by := run(`{"utilization": 100, "resets_at": "2026-09-30T06:50:00+00:00", "locked_reason": null}`)
	for _, k := range []string{"session/", "week/", "week/Fable"} {
		if by[k].Status != "ok" || by[k].UsedPercent == nil || *by[k].UsedPercent != 100 {
			t.Fatalf("%s at 100 without a lock %+v", k, by[k])
		}
	}
	by = run(`{"utilization": 100, "resets_at": "2026-09-30T06:50:00+00:00", "locked_reason": "limit_reached"}`)
	if by["session/"].Status != "full" || by["week/"].Status != "ok" {
		t.Fatalf("locked session %+v week %+v", by["session/"], by["week/"])
	}
	// Older caches without the limits array use the windows' own locks.
	home := t.TempDir()
	old := `{"oauthAccount": {"accountUuid": "acct-1"}, "cachedUsageUtilization": {"fetchedAtMs": 1790734254355, "accountUuid": "acct-1", "utilization": {
	  "five_hour": {"utilization": 100, "resets_at": "2026-09-30T06:50:00Z", "locked_reason": "limit_reached"},
	  "seven_day": {"utilization": 100, "resets_at": "2026-10-06T15:00:00Z"}}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	by = map[string]model.LimitSnapshot{}
	for _, s := range Collect(&sources.Env{Home: home, HashID: func(p, id string) string { return "a_1111111111111111" }}) {
		by[s.Window+"/"+s.Scope] = s
	}
	if by["session/"].Status != "full" || by["week/"].Status != "ok" {
		t.Fatalf("old cache session %+v week %+v", by["session/"], by["week/"])
	}
}

// Claude Code's own record of an unused limit reset becomes one "resets"
// row: at least one held ("some"), or none; only for the login's account and
// while Claude Code itself would still trust the record.
func TestClaudeHeldResetRecord(t *testing.T) {
	now := time.Now().UTC()
	ms := func(t time.Time) int64 { return t.UnixMilli() }
	hash := func(p, id string) string { return "a_" + id }
	collect := func(cache string, withMeter bool) []model.LimitSnapshot {
		t.Helper()
		home := t.TempDir()
		meter := ""
		if withMeter {
			meter = fmt.Sprintf(`"cachedUsageUtilization": {"fetchedAtMs": %d, "accountUuid": "acct-1", "utilization": {"limits": [{"kind": "weekly_all", "percent": 60, "resets_at": "2027-01-06T15:00:00Z"}]}},`, ms(now.Add(-time.Minute)))
		}
		body := `{` + meter + `"oauthAccount": {"accountUuid": "acct-1", "organizationUuid": "org-1", "organizationType": "claude_max", "planDisplayName": "Ultra"}` + cache + `}`
		if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		var rows []model.LimitSnapshot
		for _, r := range Collect(&sources.Env{Home: home, HashID: hash}) {
			if r.Window == "resets" {
				rows = append(rows, r)
			}
		}
		return rows
	}
	record := func(acct string, holds bool, checked, valid time.Time) string {
		return fmt.Sprintf(`, "unusedLimitResetStatusCache": {"accountUuid": %q, "holdsUnusedReset": %t, "checkedAt": %d, "validUntil": %d}`, acct, holds, ms(checked), ms(valid))
	}
	checked := now.Add(-2 * time.Hour)

	// Held, expiring in a day: the stored time is the reset's own expiry.
	for _, withMeter := range []bool{true, false} {
		rows := collect(record("acct-1", true, checked, checked.Add(24*time.Hour)), withMeter)
		if len(rows) != 1 {
			t.Fatalf("meter %v: %d resets rows", withMeter, len(rows))
		}
		r := rows[0]
		if r.Count == nil || *r.Count != 1 || r.Status != "some" || r.ResetsAt == nil || r.ResetsAt.Sub(checked.Add(24*time.Hour)).Abs() > time.Second ||
			r.Acct != "a_acct-1" || r.Org != "a_org|org-1" || r.Plan != "Ultra" || r.AcctQ != model.AcctRecorded || r.UsedPercent != nil ||
			r.ObservedAt.Sub(checked).Abs() > time.Second {
			t.Fatalf("meter %v: held row %+v", withMeter, r)
		}
	}
	// Held, no nearer expiry than Claude Code's own three days: no use-by time.
	if rows := collect(record("acct-1", true, checked, checked.Add(72*time.Hour)), true); len(rows) != 1 || rows[0].ResetsAt != nil || *rows[0].Count != 1 {
		t.Fatalf("three-day record: %+v", rows)
	}
	// None held: a row saying so, so the page drops the button.
	if rows := collect(record("acct-1", false, checked, checked.Add(72*time.Hour)), true); len(rows) != 1 || *rows[0].Count != 0 || rows[0].Status != "" || rows[0].ResetsAt != nil {
		t.Fatalf("none held: %+v", rows)
	}
	// Another account's record, a stale one, one from the future, an expired
	// one, and no record: no row.
	for name, cache := range map[string]string{
		"other account": record("acct-2", true, checked, checked.Add(24*time.Hour)),
		"stale":         record("acct-1", true, now.Add(-73*time.Hour), now.Add(time.Hour)),
		"future":        record("acct-1", true, now.Add(time.Hour), now.Add(24*time.Hour)),
		"expired":       record("acct-1", true, checked, now.Add(-time.Minute)),
		"no answer":     `, "unusedLimitResetStatusCache": {"accountUuid": "acct-1", "checkedAt": 1, "validUntil": 2}`,
		"none":          ``,
	} {
		if rows := collect(cache, true); len(rows) != 0 {
			t.Fatalf("%s: %+v", name, rows)
		}
	}
}

// The website's reset list goes on the signed-in login's line, one row per
// kind, and replaces Claude Code's own "at least one" record.
func TestClaudeSiteResets(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	hash := func(p, id string) string { return "a_" + id }
	home, site := t.TempDir(), t.TempDir()
	record := fmt.Sprintf(`, "unusedLimitResetStatusCache": {"accountUuid": "acct-1", "holdsUnusedReset": true, "checkedAt": %d, "validUntil": %d}`,
		now.Add(-time.Hour).UnixMilli(), now.Add(24*time.Hour).UnixMilli())
	body := `{"oauthAccount": {"accountUuid": "acct-1", "organizationUuid": "org-1", "organizationType": "claude_max", "planDisplayName": "Ultra", "emailAddress": "person@example.com"}` + record + `}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	write := func(name, account, org string, at time.Time, resets string) {
		t.Helper()
		reading := fmt.Sprintf(`{"schema":1,"accountUuid":%q,"email":"Other@Example.com","organizationUuid":%q,"observedAt":%q,"resets":%s}`, account, org, at.Format(time.RFC3339), resets)
		if err := os.WriteFile(filepath.Join(site, name), []byte(reading), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	collect := func() map[string]model.LimitSnapshot {
		rows := map[string]model.LimitSnapshot{}
		for _, r := range Collect(&sources.Env{Home: home, HashID: hash, ClaudeSite: site, Machine: "Studio PC"}) {
			if r.Window == "resets" {
				rows[r.Acct+"/"+r.Scope] = r
			}
		}
		return rows
	}
	if rows := collect(); len(rows) != 1 || rows["a_acct-1/"].Status != "some" {
		t.Fatalf("no reading yet: %+v", rows)
	}
	soon, far := now.Add(8*24*time.Hour), now.Add(500*24*time.Hour)
	write("mine.json", "acct-1", "org-1", now.Add(-10*time.Minute), fmt.Sprintf(
		`[{"kind":"Fable","count":2,"expiresAt":%q},{"kind":"Weekly","count":1,"expiresAt":%q},{"kind":"Full","count":0,"zeroSince":%q},{"kind":"5-hour","count":1,"expiresAt":%q}]`,
		soon.Format(time.RFC3339), soon.Format(time.RFC3339), now.Format(time.RFC3339), far.Format(time.RFC3339)))
	write("other.json", "acct-2", "org-2", now.Add(-10*time.Minute), `[{"kind":"Weekly","count":3}]`)
	write("old.json", "acct-3", "org-3", now.Add(-15*24*time.Hour), `[{"kind":"Weekly","count":1}]`)
	// Removed: no longer read here. Only its reader row is sent, saying so.
	gone := fmt.Sprintf(`{"schema":1,"accountUuid":"acct-4","organizationUuid":"org-4","observedAt":%q,"attemptAt":%q,"reader":"removed","resets":[{"kind":"Weekly","count":1}]}`,
		now.Add(-48*time.Hour).Format(time.RFC3339), now.Add(-time.Hour).Format(time.RFC3339))
	os.WriteFile(filepath.Join(site, "gone.json"), []byte(gone), 0o600)
	rows := collect()
	if len(rows) != 8 {
		t.Fatalf("rows: %d %+v", len(rows), rows)
	}
	// One reader row per account and organisation: this machine, how its
	// last attempt went, and when; a count of 0, so it adds no reset.
	for acct, state := range map[string]string{"a_acct-1": "ok", "a_acct-2": "ok", "a_acct-4": "removed"} {
		r, ok := rows[acct+"/reader"]
		if !ok || r.Status != state || r.Detail != "Studio PC" || r.Count == nil || *r.Count != 0 || r.ResetsAt != nil {
			t.Fatalf("reader row of %s: %+v", acct, r)
		}
	}
	if r := rows["a_acct-4/reader"]; !r.ObservedAt.Equal(now.Add(-time.Hour)) {
		t.Fatalf("a reader row's time is its last attempt: %+v", r)
	}
	if _, ok := rows["a_acct-4/Weekly"]; ok {
		t.Fatal("a removed reading still sent its resets")
	}
	fable := rows["a_acct-1/Fable"]
	if fable.Count == nil || *fable.Count != 2 || fable.Status != "" || fable.ResetsAt == nil || !fable.ResetsAt.Equal(soon) || fable.Org != "a_org|org-1" ||
		fable.OrgKind == "" || fable.Plan != "Ultra" || fable.Source != model.SourceClaudeCode || !fable.ObservedAt.Equal(now.Add(-10*time.Minute)) {
		t.Fatalf("Fable: %+v", fable)
	}
	if full := rows["a_acct-1/Full"]; full.Count == nil || *full.Count != 0 || full.ResetsAt != nil {
		t.Fatalf("a kind with none left: %+v", full)
	}
	// An expiry further off than the server accepts is left out, not sent.
	if five := rows["a_acct-1/5-hour"]; *five.Count != 1 || five.ResetsAt != nil {
		t.Fatalf("far expiry: %+v", five)
	}
	// Another account's reading: its own email, no plan or kind of organisation.
	other := rows["a_acct-2/Weekly"]
	if *other.Count != 3 || other.Label != "Other@Example.com" || other.OrgKind != "" || other.Plan != "" || other.Org != "a_org|org-2" {
		t.Fatalf("another account: %+v", other)
	}
	if mine := rows["a_acct-1/Weekly"]; mine.Label == "Other@Example.com" {
		t.Fatalf("the login's row took the website's spelling of the email: %+v", mine)
	}
	for _, r := range Collect(&sources.Env{Home: home, HashID: hash, ClaudeSite: site, Machine: "Studio PC"}) {
		if r.Window == "credit" {
			t.Fatalf("a credit row with no credit read: %+v", r)
		}
	}

	// The plan's monthly API credit from the billing page: a "credit" row of
	// scope "monthly", the month's amount, lapsing at the next grant.
	next := now.Add(10 * 24 * time.Hour)
	withCredit := fmt.Sprintf(`{"schema":1,"accountUuid":"acct-2","email":"Other@Example.com","organizationUuid":"org-2","observedAt":%q,"resets":[{"kind":"Weekly","count":3}],"credit":{"monthly":20000,"currency":"USD","nextGrantAt":%q}}`,
		now.Add(-10*time.Minute).Format(time.RFC3339), next.Format(time.RFC3339))
	os.WriteFile(filepath.Join(site, "other.json"), []byte(withCredit), 0o600)
	var credits []model.LimitSnapshot
	for _, r := range Collect(&sources.Env{Home: home, HashID: hash, ClaudeSite: site, Machine: "Studio PC"}) {
		if r.Window == "credit" {
			credits = append(credits, r)
		}
	}
	if len(credits) != 1 {
		t.Fatalf("credit rows: %+v", credits)
	}
	c := credits[0]
	if c.Acct != "a_acct-2" || c.Org != "a_org|org-2" || c.Scope != CreditMonthly || c.Remaining == nil || *c.Remaining != 20000 ||
		c.Total == nil || *c.Total != 20000 || c.Currency != "USD" || c.ResetsAt == nil || !c.ResetsAt.Equal(next) ||
		c.Count != nil || c.UsedPercent != nil || c.Label != "Other@Example.com" || !c.ObservedAt.Equal(now.Add(-10*time.Minute)) || c.Status != "" {
		t.Fatalf("credit row: %+v", c)
	}

	// The monthly row says when the reading profile is not signed in to the
	// Console.
	credit := func(console string) []model.LimitSnapshot {
		t.Helper()
		reading := fmt.Sprintf(`{"schema":1,"accountUuid":"acct-2","email":"Other@Example.com","organizationUuid":"org-2","observedAt":%q,"resets":[],"credit":{"monthly":20000,"currency":"USD","nextGrantAt":%q},"console":%s}`,
			now.Add(-10*time.Minute).Format(time.RFC3339), next.Format(time.RFC3339), console)
		os.WriteFile(filepath.Join(site, "other.json"), []byte(reading), 0o600)
		var out []model.LimitSnapshot
		for _, r := range Collect(&sources.Env{Home: home, HashID: hash, ClaudeSite: site, Machine: "Studio PC"}) {
			if r.Window == "credit" {
				out = append(out, r)
			}
		}
		return out
	}
	credits = credit(fmt.Sprintf(`{"state":"signed-out","remaining":0,"granted":0,"observedAt":%q}`, now.Add(-9*time.Minute).Format(time.RFC3339)))
	if len(credits) != 1 || credits[0].Status != CreditConsoleSignedOut {
		t.Fatalf("signed out of the Console: %+v", credits)
	}
	// The page's own Console answer sends no row of what is left: that
	// comes from the Console sessions' readings.
	credits = credit(fmt.Sprintf(`{"state":"ok","remaining":12345,"granted":20000,"observedAt":%q}`, now.Add(-9*time.Minute).Format(time.RFC3339)))
	if len(credits) != 1 || credits[0].Status != "" {
		t.Fatalf("with the Console: %+v", credits)
	}

	// What a Console session here said is left, in whichever profile (owner
	// direction 2026-12-07): a row of scope "left", on the line of the
	// Console's account (the claude.ai account) and the claude.ai
	// organisation the Console's is linked to, lapsing when the grant does.
	const consoleAcct, claudeOrg = "0a0a0a0a-0000-4000-8000-00000000000a", "0b0b0b0b-0000-4000-8000-00000000000b"
	os.MkdirAll(filepath.Join(site, "console"), 0o700)
	left := func(c string) []model.LimitSnapshot {
		t.Helper()
		reading := fmt.Sprintf(`{"schema":1,"accountUuid":%q,"email":"Other@Example.com","organizationUuid":%q,"consoleOrganizationUuid":"0c0c0c0c-0000-4000-8000-00000000000c","monthly":20000,"credit":%s}`,
			consoleAcct, claudeOrg, c)
		os.WriteFile(filepath.Join(site, "console", "x.json"), []byte(reading), 0o600)
		var out []model.LimitSnapshot
		for _, r := range Collect(&sources.Env{Home: home, HashID: hash, ClaudeSite: site, Machine: "Studio PC"}) {
			if r.Window == "credit" && r.Scope == CreditLeft {
				out = append(out, r)
			}
		}
		return out
	}
	lapses := now.Add(9 * 24 * time.Hour)
	seen := now.Add(-9 * time.Minute)
	credits = left(fmt.Sprintf(`{"state":"ok","remaining":12345,"granted":20000,"currency":"USD","expiresAt":%q,"observedAt":%q}`,
		lapses.Format(time.RFC3339), seen.Format(time.RFC3339)))
	if len(credits) != 1 {
		t.Fatalf("left rows: %+v", credits)
	}
	l := credits[0]
	if l.Remaining == nil || *l.Remaining != 12345 || l.Total == nil || *l.Total != 20000 || l.Currency != "USD" || l.ResetsAt == nil ||
		!l.ResetsAt.Equal(lapses) || !l.ObservedAt.Equal(seen) || l.Acct != "a_"+consoleAcct || l.Org != "a_org|"+claudeOrg ||
		l.Label != "Other@Example.com" || l.ID != orgSnapshotID(model.ProviderAnthropic, model.SourceClaudeCode, l.Acct, l.Org, "credit", CreditLeft) {
		t.Fatalf("left row: %+v", l)
	}
	// None granted yet (between grants): none left of the month's amount.
	credits = left(fmt.Sprintf(`{"state":"ok","remaining":0,"granted":0,"observedAt":%q}`, seen.Format(time.RFC3339)))
	if len(credits) != 1 || *credits[0].Remaining != 0 || *credits[0].Total != 20000 {
		t.Fatalf("none granted: %+v", credits)
	}
	// An answer that makes no sense, or one too old, sends no row.
	for _, c := range []string{
		fmt.Sprintf(`{"state":"ok","remaining":300,"granted":200,"observedAt":%q}`, seen.Format(time.RFC3339)),
		fmt.Sprintf(`{"state":"ok","remaining":1,"granted":2,"observedAt":%q}`, now.Add(-30*24*time.Hour).Format(time.RFC3339)),
		fmt.Sprintf(`{"state":"signed-out","remaining":1,"granted":2,"observedAt":%q}`, seen.Format(time.RFC3339)),
	} {
		if credits = left(c); len(credits) != 0 {
			t.Fatalf("%s: %+v", c, credits)
		}
	}
}

// A sign-in started from the dashboard that reads nothing yet says, on the
// dashboard's line, how it stands, with the id the reading will have.
func TestSignInRows(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	hash := func(p, id string) string { return "a_" + id }
	home, site, browser := t.TempDir(), t.TempDir(), t.TempDir()
	profile := func(name string, r accountusage.ClaudeReader) {
		t.Helper()
		dir := filepath.Join(browser, name)
		os.MkdirAll(dir, 0o700)
		os.WriteFile(filepath.Join(dir, "tokenmaxr-browser.txt"), []byte("chrome.exe\n"), 0o600)
		b, _ := json.Marshal(r)
		if err := os.WriteFile(filepath.Join(dir, "tokenmaxr-reader.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := accountusage.SignInLine{Acct: "a_acct-9", Org: "a_org|org-9", Kind: "personal"}
	// #1 was opened for a line and stopped by the browser check; #3 was
	// opened for the same line before it: #1, the later, speaks.
	profile("claude", accountusage.ClaudeReader{For: check, Wanted: "x@example.com", State: "error",
		Error:    `the Claude usage page did not load its usage in time (the page was /settings/usage, "Just a moment...")`,
		SignInAt: now.Add(-5 * time.Minute), AttemptAt: now.Add(-time.Minute)})
	profile("claude-3", accountusage.ClaudeReader{For: check, State: accountusage.ReaderSignedOut,
		SignInAt: now.Add(-50 * time.Minute), AttemptAt: now.Add(-40 * time.Minute)})
	// #2 was opened for a line a reading here already speaks for.
	read := accountusage.SignInLine{Acct: "a_acct-2", Org: "a_org|org-2", Kind: "team"}
	profile("claude-2", accountusage.ClaudeReader{For: read, SignInAt: now.Add(-5 * time.Minute), AttemptAt: now.Add(-10 * time.Minute)})
	reading := fmt.Sprintf(`{"schema":1,"accountUuid":"acct-2","organizationUuid":"org-2","observedAt":%q,"resets":[{"kind":"Weekly","count":1}]}`, now.Add(-2*time.Minute).Format(time.RFC3339))
	os.WriteFile(filepath.Join(site, "two.json"), []byte(reading), 0o600)

	var readers []model.LimitSnapshot
	for _, r := range Collect(&sources.Env{Home: home, HashID: hash, ClaudeSite: site, ClaudeBrowser: browser, Machine: "Studio PC"}) {
		if r.Window == "resets" && r.Scope == ReaderScope {
			readers = append(readers, r)
		}
	}
	if len(readers) != 2 {
		t.Fatalf("reader rows: %+v", readers)
	}
	got := map[string]model.LimitSnapshot{}
	for _, r := range readers {
		got[r.Acct] = r
	}
	if r := got["a_acct-2"]; r.Status != "ok" {
		t.Fatalf("the reading's own row: %+v", r)
	}
	r := got["a_acct-9"]
	want := orgSnapshotID(model.ProviderAnthropic, model.SourceClaudeCode, "a_acct-9", "a_org|org-9", "resets", ReaderScope+"|Studio PC")
	if r.ID != want || r.Status != accountusage.ReaderBlocked || r.Org != check.Org || r.OrgKind != "personal" || r.Label != "x@example.com" ||
		r.Detail != "Studio PC" || r.Count == nil || *r.Count != 0 || !r.ObservedAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("the sign-in's row: %+v", r)
	}
}
