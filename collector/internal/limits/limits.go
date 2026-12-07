// Package limits reads the usage meters the tools already write: Claude
// Code's cachedUsageUtilization, the newest Codex rollout rate_limits, and
// Grok's billing snapshots. It does not call a provider API.
package limits

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/accounts"
	"github.com/7-of-9/tokenmaxr/collector/internal/accountusage"
	"github.com/7-of-9/tokenmaxr/collector/internal/fsx"
	"github.com/7-of-9/tokenmaxr/collector/internal/model"
	"github.com/7-of-9/tokenmaxr/collector/internal/sources"
	"github.com/7-of-9/tokenmaxr/collector/internal/sources/jsonl"
)

// tailBytes is how much of a Codex rollout is read from the end. The current
// meter is on a recent token_count line. Tests shrink it.
var tailBytes int64 = 256 << 10

// Collect returns the newest meter per window for one home.
func Collect(env *sources.Env) []model.LimitSnapshot {
	if env == nil || env.Home == "" {
		return nil
	}
	var out []model.LimitSnapshot
	claude, login := claudeLimits(env)
	out = append(out, claudeSiteResets(env, claude, login)...)
	out = append(out, codexLimits(env)...)
	out = append(out, grokLimits(env)...)
	out = append(out, accountQuotas(env)...)
	return applyAccounts(env, out, login)
}

// applyAccounts labels a meter only when its account matches the current login,
// and adds a plan row for a signed-in account that wrote no meter, so every
// account is visible. A Claude login whose organisation is known always gets
// one: it never expires on the server (meters do, 14 days after their reset),
// so an organisation that is not signed in at the moment stays listed. The email stays off public usage; only the owner
// limits read returns it. claude is the current Claude login (nil if none):
// its plan row carries the plan and organisation, like its meters.
func applyAccounts(env *sources.Env, rows []model.LimitSnapshot, claude *claudeLogin) []model.LimitSnapshot {
	obs := accounts.Probe(env.Home, codexDir(env))
	email := map[string]string{}
	currentAcct := map[string]string{}
	for _, o := range obs {
		if env.HashID != nil {
			currentAcct[o.Provider] = env.HashID(o.Provider, o.NativeID)
		}
		if e := emailOf(o.Label); e != "" {
			email[o.Provider] = e
		}
	}
	for i := range rows {
		// A historical meter may belong to an account that is no longer
		// signed in. Never label it with the current account's email.
		if rows[i].Label == "" && (rows[i].Acct == "" || rows[i].Acct == currentAcct[rows[i].Provider]) {
			rows[i].Label = email[rows[i].Provider]
		}
	}
	rows = Dedupe(rows)
	have := map[string]bool{}
	for _, r := range rows {
		have[r.Provider+"|"+r.Acct+"|"+r.Org] = true
	}
	now := time.Now().UTC().Truncate(time.Second)
	for _, o := range obs {
		var login claudeLogin
		if o.Provider == model.ProviderAnthropic && claude != nil && claude.acct == currentAcct[o.Provider] {
			login = *claude
		}
		if login.org == "" && have[o.Provider+"|"+currentAcct[o.Provider]+"|"+login.org] {
			continue
		}
		src, ok := sourceFor(o.Provider)
		e := emailOf(o.Label)
		if !ok || e == "" {
			continue
		}
		acct, q := "", model.AcctUnknown
		if env.HashID != nil {
			if acct = env.HashID(o.Provider, o.NativeID); acct != "" {
				q = model.AcctRecorded
			}
		}
		rows = append(rows, model.LimitSnapshot{
			ID:         orgSnapshotID(o.Provider, src, acct, login.org, "plan", ""),
			Provider:   o.Provider,
			Source:     src,
			Acct:       acct,
			AcctQ:      q,
			Plan:       login.plan,
			Window:     "plan",
			Name:       login.name,
			Label:      e,
			Org:        login.org,
			OrgKind:    login.orgKind,
			ObservedAt: now,
		})
	}
	return rows
}

// EmailOf is the email in an account label ("email · org"), or "".
func EmailOf(label string) string { return emailOf(label) }

func emailOf(label string) string {
	for _, p := range strings.Split(label, " · ") {
		p = strings.TrimSpace(p)
		if strings.Count(p, "@") == 1 && !strings.ContainsAny(p, " \r\n") && len(p) <= 80 {
			return p
		}
	}
	return ""
}

func sourceFor(provider string) (string, bool) {
	switch provider {
	case model.ProviderAnthropic:
		return model.SourceClaudeCode, true
	case model.ProviderOpenAI:
		return model.SourceCodex, true
	case model.ProviderXAI:
		return model.SourceGrokCLI, true
	case "cursor":
		return "cursor", true
	case "google":
		return "gemini-cli", true
	default:
		return "", false
	}
}

// Dedupe keeps the newest ObservedAt for each snapshot id.
func Dedupe(in []model.LimitSnapshot) []model.LimitSnapshot {
	by := map[string]model.LimitSnapshot{}
	var order []string
	for _, s := range in {
		if s.ID == "" {
			continue
		}
		if prev, ok := by[s.ID]; ok {
			if !s.ObservedAt.After(prev.ObservedAt) {
				continue
			}
		} else {
			order = append(order, s.ID)
		}
		by[s.ID] = s
	}
	out := make([]model.LimitSnapshot, 0, len(order))
	for _, id := range order {
		out = append(out, by[id])
	}
	return out
}

// Fingerprint is what a snapshot says, apart from when it was read: two
// snapshots with the same fingerprint need not both be uploaded.
func Fingerprint(s model.LimitSnapshot) string {
	s.ObservedAt = time.Time{}
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// ResendAfter is how far a provider's re-report (observedAt) must advance
// before an otherwise unchanged meter is uploaded again, so the site's
// "Read … ago" tracks the provider without uploading on every tick.
const ResendAfter = 5 * time.Minute

// SentMark records what was queued for a snapshot: its fingerprint and, for
// provider-reported meters, when the provider reported it. Synthetic "plan"
// rows carry local time, not a provider time: their content counts, and the
// UTC day, so an unchanged plan row is re-queued once a day and the server's
// reading of a signed-in account never goes stale (and a server that dropped
// fields it did not know yet gets them again within a day).
func SentMark(s model.LimitSnapshot) string {
	fp := Fingerprint(s)
	if s.Window == "plan" {
		if s.ObservedAt.IsZero() {
			return fp
		}
		return fmt.Sprintf("%s#d%d", fp, s.ObservedAt.Unix()/86400)
	}
	if s.ObservedAt.IsZero() {
		return fp
	}
	return fmt.Sprintf("%s@%d", fp, s.ObservedAt.Unix())
}

// ShouldResend reports whether a snapshot whose mark is next must be queued
// given the mark last queued (prev, possibly a pre-0.2.6 bare fingerprint).
func ShouldResend(prev, next string) bool {
	if prev == next {
		return false
	}
	prevFP, prevAt, prevHasAt := splitMark(prev)
	nextFP, nextAt, nextHasAt := splitMark(next)
	if prevFP != nextFP {
		return true
	}
	if !nextHasAt {
		return false
	}
	if !prevHasAt {
		return true // first mark with a time since upgrading: refresh once
	}
	return nextAt-prevAt >= int64(ResendAfter/time.Second)
}

func splitMark(mark string) (fp string, at int64, ok bool) {
	i := strings.LastIndexByte(mark, '@')
	if i < 0 {
		return mark, 0, false
	}
	var n int64
	if _, err := fmt.Sscan(mark[i+1:], &n); err != nil {
		return mark, 0, false
	}
	return mark[:i], n, true
}

func snapshotID(provider, source, acct, window, scope string) string {
	return model.EventID("limit", provider, source, acct+"|"+window+"|"+scope)
}

// orgSnapshotID is snapshotID for a meter of organisation org (a hash): one
// login's Team seat and personal organisation are separate meters. Without
// an org it is snapshotID, so a meter keeps its id until the org is known.
func orgSnapshotID(provider, source, acct, org, window, scope string) string {
	if org == "" {
		return snapshotID(provider, source, acct, window, scope)
	}
	return model.EventID("limit", provider, source, acct+"|"+window+"|"+scope+"|o:"+org)
}

// sanitize keeps a short label. An email, or anything with one, is dropped.
func sanitize(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, "@\r\n") || len(s) > 80 {
		return ""
	}
	return s
}

func pct(v float64) *float64 { return &v }

// statusFor is "full" once a Codex window is used up (Codex reports the
// percentage it enforces). Claude windows use claudeStatus.
func statusFor(used float64) string {
	if used >= 100 {
		return "full"
	}
	return "ok"
}

func unixAuto(n int64) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	if n < 1_000_000_000_000 {
		return time.Unix(n, 0).UTC()
	}
	return time.UnixMilli(n).UTC()
}

func parseRFC(s string) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return nil
	}
	t = t.UTC()
	return &t
}

// --- Claude Code: ~/.claude.json cachedUsageUtilization ---

type claudeFile struct {
	OAuth *struct {
		AccountUUID string `json:"accountUuid"`
		OrgUUID     string `json:"organizationUuid"`
		OrgName     string `json:"organizationName"`
		Tier        string `json:"organizationRateLimitTier"`
		OrgType     string `json:"organizationType"`
		SeatTier    string `json:"seatTier"`
		PlanName    string `json:"planDisplayName"`
	} `json:"oauthAccount"`
	Cache *struct {
		FetchedAtMs int64      `json:"fetchedAtMs"`
		AccountUUID string     `json:"accountUuid"`
		Utilization claudeUtil `json:"utilization"`
	} `json:"cachedUsageUtilization"`
	// Resets is Claude Code's own record of whether the account holds an
	// unused limit reset (times in milliseconds).
	Resets *struct {
		AccountUUID      string `json:"accountUuid"`
		HoldsUnusedReset *bool  `json:"holdsUnusedReset"`
		CheckedAt        int64  `json:"checkedAt"`
		ValidUntil       int64  `json:"validUntil"`
	} `json:"unusedLimitResetStatusCache"`
}

// claudeUtil is Claude Code's usage answer: the get_usage control response's
// rate_limits, which Claude Code also caches in ~/.claude.json.
type claudeUtil struct {
	FiveHour *claudeWin `json:"five_hour"`
	SevenDay *claudeWin `json:"seven_day"`
	Extra    *struct {
		IsEnabled      bool    `json:"is_enabled"`
		Utilization    float64 `json:"utilization"`
		DisabledReason string  `json:"disabled_reason"`
	} `json:"extra_usage"`
	Limits []struct {
		Kind    string  `json:"kind"`
		Percent float64 `json:"percent"`
		// PercentPrecise is the same figure to one decimal; Percent is
		// rounded up from it.
		PercentPrecise *float64 `json:"percent_precise"`
		ResetsAt       string   `json:"resets_at"`
		Scope          *struct {
			Model *struct {
				DisplayName string `json:"display_name"`
			} `json:"model"`
		} `json:"scope"`
	} `json:"limits"`
}

type claudeWin struct {
	Utilization        float64  `json:"utilization"`
	UtilizationPrecise *float64 `json:"utilization_precise"`
	ResetsAt           string   `json:"resets_at"`
	LockedReason       string   `json:"locked_reason"`
}

// precise is a Claude percentage to one decimal when Claude gave it (and it
// agrees with the whole figure), else the whole figure.
func precise(whole float64, p *float64) float64 {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) || *p < 0 || *p > 100 || math.Abs(*p-whole) > 1 {
		return whole
	}
	return *p
}

// weekResets is when a reading's weekly window resets (nil if it has none).
func (u *claudeUtil) weekResets() *time.Time {
	for _, l := range u.Limits {
		if l.Kind == "weekly_all" {
			return parseRFC(l.ResetsAt)
		}
	}
	if u.SevenDay != nil {
		return parseRFC(u.SevenDay.ResetsAt)
	}
	return nil
}

// claudeOwnReading is the collector's own Claude Code reading
// (accountusage.ClaudeReading).
type claudeOwnReading struct {
	Schema      int        `json:"schema"`
	FetchedAtMs int64      `json:"fetchedAtMs"`
	AccountUUID string     `json:"accountUuid"`
	OrgUUID     string     `json:"organizationUuid"`
	Utilization claudeUtil `json:"utilization"`
}

func readClaudeOwn(path string) *claudeOwnReading {
	if path == "" {
		return nil
	}
	if st, err := os.Stat(path); err != nil || st.Size() > 1<<20 {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var r claudeOwnReading
	if json.Unmarshal(b, &r) != nil || r.Schema != 1 || r.AccountUUID == "" || r.FetchedAtMs <= 0 ||
		unixAuto(r.FetchedAtMs).After(time.Now().Add(2*time.Minute)) {
		return nil
	}
	return &r
}

// sameWeekSlack is how far two readings of one account's weekly window may
// disagree on its reset (Claude's reset times wobble by about a second). Two
// accounts' windows are hours apart unless they started within minutes of
// each other.
const sameWeekSlack = 10 * time.Minute

// sameAccountWeek reports whether a cache read at cacheAt can be the account
// of the collector's own earlier reading: its weekly window resets when the
// own reading's does, or the own reading's window has passed. A cache that
// does not (seen 2026-12-06: a session still on the account the machine had
// signed out of wrote that account's meters under the new login's id) is
// another account's.
func sameAccountWeek(cache, own *claudeUtil, cacheAt time.Time) bool {
	o, c := own.weekResets(), cache.weekResets()
	if o == nil || c == nil || !o.After(cacheAt) {
		return true
	}
	d := c.Sub(*o)
	return d <= sameWeekSlack && d >= -sameWeekSlack
}

// claudeStatus is "full" only when Claude says the window is locked. Its
// percentage is a rounded estimate: a session reads 100 while Claude Code still
// answers (owner, 2026-11-03: "it is not currently limited"), so 100 alone
// means an empty gauge, not a limit.
func claudeStatus(w *claudeWin) string {
	if w != nil && strings.TrimSpace(w.LockedReason) != "" {
		return "full"
	}
	return "ok"
}

func claudePlan(tier string) string {
	switch {
	case strings.Contains(tier, "max_20x"):
		return "Max (20x)"
	case strings.Contains(tier, "max_5x"):
		return "Max (5x)"
	case strings.Contains(tier, "_max"):
		return "Max"
	case strings.Contains(tier, "pro"):
		return "Pro"
	case strings.HasPrefix(tier, "default_"):
		// An internal tier code such as default_raven names no plan.
		return ""
	default:
		return sanitize(tier)
	}
}

// claudePlanLabel is the plan as Claude Code itself displays it
// (planDisplayName: "Ultra", "Max", "Pro", "Team"; owner report 2026-11-02:
// "claude renamed Max to Ultra"), keeping the detail the tier or seat adds to
// that name ("Max (20x)", "Team (Premium)"). Without a display name it is the
// plan the tier code names, else the organisation's.
func claudePlanLabel(display, tier, orgType, seat string) string {
	fromTier, fromOrg := claudePlan(tier), claudeOrgPlan(orgType, seat)
	name := sanitize(display)
	if name == "" {
		if fromTier != "" {
			return fromTier
		}
		return fromOrg
	}
	for _, p := range []string{fromTier, fromOrg} {
		if strings.HasPrefix(strings.ToLower(p), strings.ToLower(name)+" (") {
			return p
		}
	}
	return name
}

// claudeOrgPlan is the plan an organisation's type names ("claude_team",
// "claude_enterprise", ...), with a Team or Enterprise seat's tier
// ("team_premium": Premium); "" when it names none.
func claudeOrgPlan(orgType, seat string) string {
	plan := ""
	switch t := strings.ToLower(orgType); {
	case strings.Contains(t, "enterprise"):
		plan = "Enterprise"
	case strings.Contains(t, "team"):
		plan = "Team"
	case strings.Contains(t, "max"):
		plan = "Max"
	case strings.Contains(t, "pro"):
		plan = "Pro"
	default:
		return ""
	}
	switch s := strings.ToLower(seat); {
	case strings.Contains(s, "premium"):
		plan += " (Premium)"
	case strings.Contains(s, "standard"):
		plan += " (Standard)"
	}
	return plan
}

// claudeOrgKind is the kind of organisation a type names: "team",
// "enterprise" or "personal" (claude_max, claude_pro, ...); "" if none is
// given. It is the kind and not the type so that a personal upgrade from Pro
// to Max stays the same account.
func claudeOrgKind(orgType string) string {
	switch t := strings.ToLower(strings.TrimSpace(orgType)); {
	case t == "":
		return ""
	case strings.Contains(t, "enterprise"):
		return "enterprise"
	case strings.Contains(t, "team"):
		return "team"
	default:
		return "personal"
	}
}

// ClaudeOrg is the hashed organisation of the Claude login in home ("" if
// none or no hash). The collector notes it before asking Claude Code for a
// fresh usage reading, so that reading counts as the new organisation's.
func ClaudeOrg(home string, hash func(provider, nativeID string) string) string {
	if hash == nil {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		return ""
	}
	var f claudeFile
	if json.Unmarshal(b, &f) != nil || f.OAuth == nil || f.OAuth.AccountUUID == "" || f.OAuth.OrgUUID == "" {
		return ""
	}
	return hash(model.ProviderAnthropic, "org|"+f.OAuth.OrgUUID)
}

// RetainFor is how long past its reset a retained meter is still published
// (the server's GET /api/limits keeps the same).
const RetainFor = 14 * 24 * time.Hour

// RetainOrgMeters keeps the last snapshots of each organisation (provider,
// acct, org) a machine has read, so an organisation that is no longer signed
// in keeps its last reading where only the current one is published (GitHub
// Pages' owner.json; the server keeps every row itself). It returns current
// plus the kept snapshots of organisations current does not cover, with their
// original ObservedAt, and the snapshots to keep. A meter is dropped 14 days
// after its reset; a row with no reset (the plan row) is kept.
func RetainOrgMeters(kept map[string]model.LimitSnapshot, current []model.LimitSnapshot, now time.Time) ([]model.LimitSnapshot, map[string]model.LimitSnapshot) {
	orgKey := func(s model.LimitSnapshot) string { return s.Provider + "|" + s.Acct + "|" + s.Org }
	next := map[string]model.LimitSnapshot{}
	live := map[string]bool{}
	for _, s := range current {
		if s.Org == "" {
			continue
		}
		live[orgKey(s)] = true
		next[s.ID] = s
	}
	out := append([]model.LimitSnapshot(nil), current...)
	for id, s := range kept {
		if s.Org == "" || live[orgKey(s)] || s.ResetsAt != nil && now.Sub(*s.ResetsAt) > RetainFor {
			continue
		}
		next[id] = s
		out = append(out, s)
	}
	return out, next
}

// claudeLogin is who ~/.claude.json says is signed in: the account and
// organisation hashes, the organisation's kind, plan and name.
type claudeLogin struct {
	acct, org, orgKind, plan, name string
}

func claudeWindow(kind string) string {
	switch kind {
	case "session", "five_hour":
		return "session"
	case "weekly_all", "weekly", "seven_day":
		return "week"
	case "weekly_scoped":
		return "week"
	default:
		if kind == "" || strings.ContainsAny(kind, " @") {
			return ""
		}
		return kind
	}
}

func claudeLimits(env *sources.Env) ([]model.LimitSnapshot, *claudeLogin) {
	b, err := os.ReadFile(filepath.Join(env.Home, ".claude.json"))
	if err != nil {
		return nil, nil
	}
	var f claudeFile
	if json.Unmarshal(b, &f) != nil {
		return nil, nil
	}
	var login *claudeLogin
	var switched time.Time
	if f.OAuth != nil && f.OAuth.AccountUUID != "" {
		// A Team or Enterprise seat reports an internal tier code
		// (default_raven); the organisation's type names the plan.
		login = &claudeLogin{name: sanitize(f.OAuth.OrgName), plan: claudePlanLabel(f.OAuth.PlanName, f.OAuth.Tier, f.OAuth.OrgType, f.OAuth.SeatTier)}
		if env.HashID != nil {
			login.acct = env.HashID(model.ProviderAnthropic, f.OAuth.AccountUUID)
			if f.OAuth.OrgUUID != "" {
				login.org = env.HashID(model.ProviderAnthropic, "org|"+f.OAuth.OrgUUID)
			}
		}
		if login.org != "" {
			login.orgKind = claudeOrgKind(f.OAuth.OrgType)
			if env.OrgSince != nil {
				switched = env.OrgSince(model.ProviderAnthropic, login.org)
			}
		}
	}
	held := claudeHeldReset(env, &f, login, switched)
	hash := func(id string) string {
		if env.HashID == nil || id == "" {
			return ""
		}
		return env.HashID(model.ProviderAnthropic, id)
	}
	var out []model.LimitSnapshot
	// The collector's own reading names its account and organisation
	// exactly; the plan and name are the login's when it is the same one.
	own := readClaudeOwn(env.ClaudeQuota)
	var ownAt time.Time
	if own != nil {
		ownAt = unixAuto(own.FetchedAtMs)
		var who claudeLogin
		if own.OrgUUID != "" {
			who.org = hash("org|" + own.OrgUUID)
		}
		if login != nil && f.OAuth.AccountUUID == own.AccountUUID && f.OAuth.OrgUUID == own.OrgUUID {
			who = *login
		}
		acct, q := hash(own.AccountUUID), model.AcctUnknown
		if acct != "" {
			q = model.AcctRecorded
		}
		out = append(out, claudeMeters(&own.Utilization, acct, q, who, ownAt)...)
	}
	if f.Cache == nil {
		return append(out, held...), login
	}
	uuid := f.Cache.AccountUUID
	if uuid == "" && f.OAuth != nil {
		uuid = f.OAuth.AccountUUID
	}
	acct, q := hash(uuid), model.AcctUnknown
	if acct != "" {
		q = model.AcctRecorded
	}
	// The plan and organisation are the login's. They describe the cached
	// meters only when the cache is the login's account: right after a
	// switch it can still hold the previous one's.
	var who claudeLogin
	if login != nil && f.OAuth.AccountUUID == uuid {
		who = *login
	}
	observed := unixAuto(f.Cache.FetchedAtMs)
	if observed.IsZero() {
		if st, err := os.Stat(filepath.Join(env.Home, ".claude.json")); err == nil {
			observed = st.ModTime().UTC()
		}
	}
	if !switched.IsZero() && observed.Before(switched) {
		// The login moved to another organisation after this cache was
		// read (a Team seat and the same person's personal organisation
		// share an account): it is the other organisation's until Claude
		// Code reads it again. The plan row stands in until then.
		return append(out, held...), login
	}
	if own != nil && uuid == own.AccountUUID && observed.After(ownAt) && !sameAccountWeek(&f.Cache.Utilization, &own.Utilization, observed) {
		// Another account's meters under this one's id (any running Claude
		// Code session rewrites the cache): the own reading stands.
		return append(out, held...), login
	}
	out = append(out, claudeMeters(&f.Cache.Utilization, acct, q, who, observed)...)
	return append(out, held...), login
}

// claudeMeters are the plan windows of one Claude Code usage reading.
func claudeMeters(u *claudeUtil, acct, q string, who claudeLogin, observed time.Time) []model.LimitSnapshot {
	var out []model.LimitSnapshot
	add := func(window, scope, detail, status string, used float64, hasUsed bool, resets *time.Time) {
		if window == "" {
			return
		}
		s := model.LimitSnapshot{
			ID:         orgSnapshotID(model.ProviderAnthropic, model.SourceClaudeCode, acct, who.org, window, scope),
			Provider:   model.ProviderAnthropic,
			Source:     model.SourceClaudeCode,
			Acct:       acct,
			AcctQ:      q,
			Plan:       who.plan,
			Window:     window,
			Scope:      scope,
			Name:       who.name,
			Org:        who.org,
			OrgKind:    who.orgKind,
			Detail:     detail,
			ResetsAt:   resets,
			ObservedAt: observed,
			Status:     status,
		}
		if hasUsed {
			s.UsedPercent = pct(used)
		}
		out = append(out, s)
	}
	if len(u.Limits) > 0 {
		for _, row := range u.Limits {
			scope := ""
			if row.Scope != nil && row.Scope.Model != nil {
				scope = sanitize(row.Scope.Model.DisplayName)
			}
			var win *claudeWin
			switch row.Kind {
			case "session":
				win = u.FiveHour
			case "weekly_all":
				win = u.SevenDay
			}
			add(claudeWindow(row.Kind), scope, "", claudeStatus(win), precise(row.Percent, row.PercentPrecise), true, parseRFC(row.ResetsAt))
		}
	} else {
		if u.FiveHour != nil {
			add("session", "", "", claudeStatus(u.FiveHour), precise(u.FiveHour.Utilization, u.FiveHour.UtilizationPrecise), true, parseRFC(u.FiveHour.ResetsAt))
		}
		if u.SevenDay != nil {
			add("week", "", "", claudeStatus(u.SevenDay), precise(u.SevenDay.Utilization, u.SevenDay.UtilizationPrecise), true, parseRFC(u.SevenDay.ResetsAt))
		}
	}
	if u.Extra != nil {
		detail := ""
		status := "ok"
		if !u.Extra.IsEnabled {
			status = "disabled"
			detail = sanitize(strings.ReplaceAll(u.Extra.DisabledReason, "_", " "))
		}
		add("extra", "", detail, status, u.Extra.Utilization, true, nil)
	}
	return out
}

// claudeResetCheckKeep is how long Claude Code itself trusts its record of an
// unused limit reset.
const claudeResetCheckKeep = 72 * time.Hour

// claudeHeldReset is the signed-in account's unused limit reset as Claude
// Code recorded it (unusedLimitResetStatusCache): only whether one is held,
// not how many or of what kind, so the row is a count of 1 with the status
// "some" (at least one), or 0 when Claude Code found none. Anthropic lists
// the resets themselves to its own apps only, so this record, written when
// Claude Code checks, is all a collector can read; with no record there is
// no row. The record is used as Claude Code uses it: for the login's own
// account, while the check is under three days old and still valid.
func claudeHeldReset(env *sources.Env, f *claudeFile, login *claudeLogin, switched time.Time) []model.LimitSnapshot {
	c := f.Resets
	if c == nil || c.HoldsUnusedReset == nil || login == nil || login.acct == "" || c.AccountUUID == "" || c.AccountUUID != f.OAuth.AccountUUID {
		return nil
	}
	checked, valid, now := unixAuto(c.CheckedAt), unixAuto(c.ValidUntil), time.Now().UTC()
	if checked.IsZero() || checked.After(now) || now.Sub(checked) >= claudeResetCheckKeep || !valid.After(now) {
		return nil
	}
	if !switched.IsZero() && checked.Before(switched) {
		return nil // checked under the account's other organisation
	}
	row := model.LimitSnapshot{
		ID:         orgSnapshotID(model.ProviderAnthropic, model.SourceClaudeCode, login.acct, login.org, "resets", ""),
		Provider:   model.ProviderAnthropic,
		Source:     model.SourceClaudeCode,
		Acct:       login.acct,
		AcctQ:      model.AcctRecorded,
		Plan:       login.plan,
		Window:     "resets",
		Name:       login.name,
		Org:        login.org,
		OrgKind:    login.orgKind,
		ObservedAt: checked.Truncate(time.Second),
	}
	n := 0
	if *c.HoldsUnusedReset {
		n, row.Status = 1, "some"
		// Claude Code stores the earlier of "three days after the check"
		// and the reset's own expiry: an earlier time is the expiry.
		if valid.Before(checked.Add(claudeResetCheckKeep - time.Minute)) {
			row.ResetsAt = &valid
		}
	}
	row.Count = &n
	return []model.LimitSnapshot{row}
}

// claudeSiteKeep is how long a reading of the Claude website's usage page is
// reported after its last attempt. A profile that has been removed, or not
// read for two weeks, then drops out.
const claudeSiteKeep = 14 * 24 * time.Hour

// maxResetExpiry is the furthest expiry the server accepts.
const maxResetExpiry = 399 * 24 * time.Hour

// ReaderScope marks a "resets" row that says who reads an account's resets
// from the Claude website: this machine (its label in detail), how its last
// attempt went (status "ok", "signed-out" or "removed") and when
// (observedAt). Its count is 0, so a page that does not know it counts
// nothing. Its id names the machine: each machine that reads an account
// has its own row.
const ReaderScope = "reader"

// CreditMonthly is the scope of a "credit" row that is a plan's monthly API
// credit as claude.ai's billing page shows it: the month's amount, not what
// is left of it (claudeSiteResets). Its status is CreditConsoleSignedOut
// while the profile that read it is not signed in to the Console, so what is
// left is not known.
const (
	CreditMonthly          = "monthly"
	CreditConsoleSignedOut = "console-signed-out"
)

// CreditLeft is the scope of a "credit" row that is what the Console says is
// left of the plan's API credit (owner direction 2026-12-06: "I want to know
// how much is left"): remaining and the amount granted, in minor units,
// lapsing at resetsAt (accountusage.ClaudeConsoleCredit).
const CreditLeft = "left"

// claudeSiteResets adds, to the Claude rows, the unused limit resets that
// the Claude website's usage page lists (accountusage.RefreshClaudeWeb): one
// "resets" row per kind (Fable, Weekly, ...) with its count and first
// expiry, and one reader row. The website's list is exact, so it replaces
// Claude Code's own "at least one" record for the same account and
// organisation. A reading for the account and organisation Claude Code is
// signed in to carries that login's plan and organisation, so the page puts
// it on the same line.
func claudeSiteResets(env *sources.Env, rows []model.LimitSnapshot, login *claudeLogin) []model.LimitSnapshot {
	if env.ClaudeSite == "" || env.HashID == nil {
		return rows
	}
	now := time.Now().UTC()
	machine := strings.TrimSpace(env.Machine)
	// The lines a reading here speaks for.
	read := map[string]bool{}
	for _, r := range accountusage.ReadClaudeWeb(env.ClaudeSite) {
		seen := r.LastSeen()
		if seen.After(now.Add(2*time.Minute)) || now.Sub(seen) > claudeSiteKeep {
			continue
		}
		acct := env.HashID(model.ProviderAnthropic, r.AccountUUID)
		org := env.HashID(model.ProviderAnthropic, "org|"+r.OrgUUID)
		if acct == "" || org == "" {
			continue
		}
		if r.Reader != accountusage.ReaderRemoved {
			read[acct+"|"+org] = true
		}
		// The signed-in login's rows are labelled with its own email later
		// (applyAccounts); another account's carry the website's.
		who, label := claudeLogin{acct: acct, org: org}, emailOf(r.Email)
		if login != nil && login.acct == acct && login.org == org {
			who, label = *login, ""
		}
		row := func(scope string) model.LimitSnapshot {
			return model.LimitSnapshot{
				ID:       orgSnapshotID(model.ProviderAnthropic, model.SourceClaudeCode, acct, org, "resets", scope),
				Provider: model.ProviderAnthropic, Source: model.SourceClaudeCode, Acct: acct, AcctQ: model.AcctRecorded,
				Label: label, Plan: who.plan, Window: "resets", Scope: scope, Name: who.name, Org: org, OrgKind: who.orgKind,
			}
		}
		state := r.Reader
		if state == "" {
			state = accountusage.ReaderOK
		}
		zero := 0
		reader := row(ReaderScope)
		reader.ID = orgSnapshotID(model.ProviderAnthropic, model.SourceClaudeCode, acct, org, "resets", ReaderScope+"|"+machine)
		reader.Detail, reader.Status, reader.Count, reader.ObservedAt = sanitize(machine), state, &zero, seen
		rows = append(rows, reader)
		if state == accountusage.ReaderRemoved {
			continue
		}
		kept := rows[:0:0]
		for _, x := range rows {
			if x.Window == "resets" && x.Acct == acct && x.Org == org && x.Status == "some" {
				continue
			}
			kept = append(kept, x)
		}
		rows = kept
		if c := r.Credit; c != nil && c.Monthly > 0 && c.Monthly <= maxCreditMinor {
			// The plan's monthly API credit (claude.ai's billing page): a
			// "credit" window of scope "monthly", the month's amount as both
			// remaining and total (what is left is the Console's), lapsing
			// when the next is granted.
			amount, total := c.Monthly, c.Monthly
			x := row(CreditMonthly)
			x.ID = orgSnapshotID(model.ProviderAnthropic, model.SourceClaudeCode, acct, org, "credit", CreditMonthly)
			x.Window, x.Remaining, x.Total, x.Currency, x.ObservedAt = "credit", &amount, &total, c.Currency, r.ObservedAt
			if c.NextGrantAt != nil && c.NextGrantAt.After(now) {
				x.ResetsAt = c.NextGrantAt
			}
			if left := r.Console; left != nil && left.State == accountusage.ConsoleSignedOut {
				x.Status = CreditConsoleSignedOut
			}
			rows = append(rows, x)
			// What is left comes from the Console sessions' own readings
			// (claudeConsoleLeft), whichever profile's session said it.
		}
		for _, held := range r.Resets {
			kind := sanitize(held.Kind)
			if kind == "" || kind == ReaderScope || held.Count < 0 || held.Count > 999 {
				continue
			}
			n := held.Count
			x := row(kind)
			x.Count, x.ObservedAt = &n, r.ObservedAt
			if held.ExpiresAt != nil && n > 0 && held.ExpiresAt.Sub(now) < maxResetExpiry {
				x.ResetsAt = held.ExpiresAt
			}
			rows = append(rows, x)
		}
	}
	rows = append(rows, claudeConsoleLeft(env, login, now)...)
	return append(rows, signInRows(env, read, machine, now)...)
}

// claudeConsoleLeft are the "credit" rows of scope CreditLeft: what a
// Console session on this machine said is left of the API credit each
// claude.ai organisation's plan grants (accountusage.ReadClaudeConsole), the
// plan's grants that have not expired, together, lapsing when the first with
// something left expires. A session in any profile counts (owner direction
// 2026-12-07: "It just needs to be signed in somewhere"): the Console's
// account is the claude.ai account, so the row has the id and line a reading
// of the account's own profile would give it.
func claudeConsoleLeft(env *sources.Env, login *claudeLogin, now time.Time) []model.LimitSnapshot {
	var out []model.LimitSnapshot
	for _, r := range accountusage.ReadClaudeConsole(env.ClaudeSite) {
		left := r.Credit
		if left.ObservedAt.After(now.Add(2*time.Minute)) || now.Sub(left.ObservedAt) > claudeSiteKeep ||
			left.Remaining < 0 || left.Remaining > maxCreditMinor || left.Granted < left.Remaining || left.Granted > maxCreditMinor {
			continue
		}
		acct := env.HashID(model.ProviderAnthropic, r.AccountUUID)
		org := env.HashID(model.ProviderAnthropic, "org|"+r.OrgUUID)
		if acct == "" || org == "" {
			continue
		}
		// None left of none granted is the month's amount spent.
		remaining, granted := left.Remaining, left.Granted
		if granted == 0 {
			granted = r.Monthly
		}
		if granted <= 0 || granted > maxCreditMinor {
			continue
		}
		who, label := claudeLogin{acct: acct, org: org}, emailOf(r.Email)
		if login != nil && login.acct == acct && login.org == org {
			who, label = *login, ""
		}
		y := model.LimitSnapshot{
			ID:       orgSnapshotID(model.ProviderAnthropic, model.SourceClaudeCode, acct, org, "credit", CreditLeft),
			Provider: model.ProviderAnthropic, Source: model.SourceClaudeCode, Acct: acct, AcctQ: model.AcctRecorded,
			Label: label, Plan: who.plan, Window: "credit", Scope: CreditLeft, Name: who.name, Org: org, OrgKind: who.orgKind,
			Remaining: &remaining, Total: &granted, Currency: "USD", ObservedAt: left.ObservedAt,
		}
		if left.Currency != "" {
			y.Currency = left.Currency
		}
		if left.ExpiresAt != nil && left.ExpiresAt.After(now) && left.ExpiresAt.Sub(now) < maxResetExpiry {
			y.ResetsAt = left.ExpiresAt
		}
		out = append(out, y)
	}
	return out
}

// signInRows are the reader rows of sign-ins started from the dashboard
// that do not read their line yet (accountusage.SignInStatus): on the line
// the button was on, with the id this machine's reading of it will have,
// so the reading replaces it. read are the lines this machine's readings
// speak for. One row per line: the profile whose window was opened last.
func signInRows(env *sources.Env, read map[string]bool, machine string, now time.Time) []model.LimitSnapshot {
	if env.ClaudeBrowser == "" {
		return nil
	}
	hashOf := func(id string) string { return env.HashID(model.ProviderAnthropic, id) }
	type pending struct {
		p      accountusage.ClaudeProfile
		status string
		at     time.Time
	}
	lines := map[string]pending{}
	for _, p := range accountusage.ClaudeProfiles(env.ClaudeBrowser) {
		status, at, ok := p.SignInStatus(hashOf, now)
		key := p.For.Acct + "|" + p.For.Org
		if !ok || read[key] || (!p.InUse && now.Sub(at) > claudeSiteKeep) {
			continue
		}
		if held, ok := lines[key]; ok && !p.SignInAt.After(held.p.SignInAt) {
			continue
		}
		lines[key] = pending{p, status, at}
	}
	var out []model.LimitSnapshot
	for _, key := range slices.Sorted(maps.Keys(lines)) {
		l := lines[key]
		zero := 0
		out = append(out, model.LimitSnapshot{
			ID:       orgSnapshotID(model.ProviderAnthropic, model.SourceClaudeCode, l.p.For.Acct, l.p.For.Org, "resets", ReaderScope+"|"+machine),
			Provider: model.ProviderAnthropic, Source: model.SourceClaudeCode, Acct: l.p.For.Acct, AcctQ: model.AcctRecorded,
			Label: emailOf(l.p.Wanted), Window: "resets", Scope: ReaderScope, Org: l.p.For.Org, OrgKind: l.p.For.Kind,
			Detail: sanitize(machine), Status: l.status, Count: &zero, ObservedAt: l.at.UTC(),
		})
	}
	return out
}

// --- Codex: newest rate_limits in each rollout ---

func codexDir(env *sources.Env) string {
	if env.CodexHome != "" {
		return env.CodexHome
	}
	return filepath.Join(env.Home, ".codex")
}

type codexRates struct {
	LimitName *string   `json:"limit_name"`
	Primary   *codexWin `json:"primary"`
	Secondary *codexWin `json:"secondary"`
	PlanType  *string   `json:"plan_type"`
	// ResetCredits is written only by the collector's own reading
	// (accountusage.CodexResets): the account's unused limit resets.
	ResetCredits *struct {
		Available      int    `json:"available"`
		FirstExpiresAt int64  `json:"first_expires_at"`
		Title          string `json:"title"`
	} `json:"reset_credits"`
}

type codexWin struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int     `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at"`
	// ResetsIn is what older Codex builds wrote instead of resets_at:
	// seconds from the reading.
	ResetsIn *int64 `json:"resets_in_seconds"`
}

type codexLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type             string      `json:"type"`
		ID               string      `json:"id"`
		CreatorAccountID string      `json:"creator_account_id"`
		RateLimits       *codexRates `json:"rate_limits"`
	} `json:"payload"`
}

func minutesWindow(m int) string {
	switch {
	case m <= 0:
		return ""
	case m <= 12*60:
		return "session"
	case m >= 24*60:
		return "week"
	default:
		return fmt.Sprintf("%dm", m)
	}
}

func codexPlan(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "":
		return ""
	case "pro":
		return "Pro"
	case "plus":
		return "Plus"
	case "team":
		return "Team"
	case "business":
		return "Business"
	case "enterprise":
		return "Enterprise"
	default:
		return sanitize(p)
	}
}

func codexLimits(env *sources.Env) []model.LimitSnapshot {
	var out []model.LimitSnapshot
	// Linked session folders are followed, each real folder once (fsx.WalkFollow).
	roots := []string{filepath.Join(codexDir(env), "sessions"), filepath.Join(codexDir(env), "archived_sessions")}
	fsx.WalkFollow(roots, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(d.Name(), "rollout-") || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		out = append(out, codexFile(env, p)...)
		return nil
	})
	// A fresh reading fetched through Codex's app server, written in the
	// rollout format; Dedupe keeps whichever reading is newest.
	if env.CodexQuota != "" {
		out = append(out, codexFile(env, env.CodexQuota)...)
	}
	return out
}

func codexFile(env *sources.Env, path string) []model.LimitSnapshot {
	head, tail, err := readEdges(path)
	if err != nil {
		return nil
	}
	var creator string
	for _, line := range bytes.Split(head, []byte("\n")) {
		var l codexLine
		if jsonl.Decode(line, &l) && l.Type == "session_meta" {
			creator = l.Payload.CreatorAccountID
			break
		}
	}
	lines := bytes.Split(tail, []byte("\n"))
	var found *codexLine
	var foundTS time.Time
	for i := len(lines) - 1; i >= 0; i-- {
		var l codexLine
		if !jsonl.Decode(lines[i], &l) || l.Payload.RateLimits == nil {
			continue
		}
		ts, ok := jsonl.ParseTime(l.Timestamp)
		if !ok {
			continue
		}
		found = &l
		foundTS = ts.UTC()
		break
	}
	if found == nil {
		return nil
	}
	rl := found.Payload.RateLimits
	plan := ""
	if rl.PlanType != nil {
		plan = codexPlan(*rl.PlanType)
	}
	scope := ""
	if rl.LimitName != nil {
		scope = sanitize(*rl.LimitName)
	}
	acct, q := "", model.AcctUnknown
	if env.CodexQuota != "" && filepath.Clean(path) == filepath.Clean(env.CodexQuota) {
		// Only our account/rateLimits/read response names the quota owner.
		// A normal rollout's creator names the thread's ORIGINAL account.
		if creator != "" && env.HashID != nil {
			acct, q = env.HashID(model.ProviderOpenAI, creator), model.AcctRecorded
		}
	} else if env.Attribute != nil {
		// No thread id or creator hint: both survive account switches. Only
		// an observed login timeline is strong enough for a rollout meter.
		acct, q = env.Attribute(model.ProviderOpenAI, foundTS, "", sources.Hint{})
		if q != model.AcctTimeline {
			return nil
		}
	}
	if acct == "" {
		return nil
	}
	primaryName := ""
	quotaSource := "login-timeline"
	if q == model.AcctRecorded {
		quotaSource = "account-api"
	}
	if rl.Primary != nil {
		primaryName = minutesWindow(rl.Primary.WindowMinutes)
	}
	var out []model.LimitSnapshot
	add := func(which string, w *codexWin) {
		if w == nil {
			return
		}
		window := minutesWindow(w.WindowMinutes)
		if window == "" {
			return
		}
		sc := scope
		if which == "secondary" && window == primaryName {
			if sc != "" {
				sc += " "
			}
			sc += "secondary"
		}
		resets := unixAuto(w.ResetsAt)
		if resets.IsZero() && w.ResetsIn != nil && *w.ResetsIn >= 0 {
			resets = foundTS.Add(time.Duration(*w.ResetsIn) * time.Second)
		}
		var resetsAt *time.Time
		if !resets.IsZero() {
			resetsAt = &resets
		}
		used := w.UsedPercent
		out = append(out, model.LimitSnapshot{
			ID:          snapshotID(model.ProviderOpenAI, model.SourceCodex, acct, window, sc),
			QuotaSource: quotaSource,
			Provider:    model.ProviderOpenAI,
			Source:      model.SourceCodex,
			Acct:        acct,
			AcctQ:       q,
			Plan:        plan,
			Window:      window,
			Scope:       sc,
			UsedPercent: pct(used),
			ResetsAt:    resetsAt,
			ObservedAt:  foundTS,
			Status:      statusFor(used),
		})
	}
	add("primary", rl.Primary)
	add("secondary", rl.Secondary)
	// The account's unused limit resets, from the collector's own reading
	// only: a "resets" row, sent with none left too, so a used reset shows.
	if rc := rl.ResetCredits; rc != nil && q == model.AcctRecorded && rc.Available >= 0 {
		n := min(rc.Available, 999)
		var expires *time.Time
		if t := unixAuto(rc.FirstExpiresAt); n > 0 && !t.IsZero() {
			expires = &t
		}
		out = append(out, model.LimitSnapshot{
			ID:          snapshotID(model.ProviderOpenAI, model.SourceCodex, acct, "resets", ""),
			QuotaSource: quotaSource,
			Provider:    model.ProviderOpenAI,
			Source:      model.SourceCodex,
			Acct:        acct,
			AcctQ:       q,
			Plan:        plan,
			Window:      "resets",
			Detail:      sanitize(rc.Title),
			Count:       &n,
			ResetsAt:    expires,
			ObservedAt:  foundTS,
		})
	}
	return out
}

// readEdges returns the start of the file and its tail. A tail that is not
// the whole file begins on a line boundary.
func readEdges(path string) (head, tail []byte, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	headN := int64(32 << 10)
	if st.Size() < headN {
		headN = st.Size()
	}
	head = make([]byte, headN)
	if _, err = io.ReadFull(f, head); err != nil && err != io.ErrUnexpectedEOF {
		return nil, nil, err
	}
	if st.Size() <= tailBytes {
		all, err := os.ReadFile(path)
		return all, all, err
	}
	if _, err = f.Seek(-tailBytes, io.SeekEnd); err != nil {
		return nil, nil, err
	}
	tail, err = io.ReadAll(f)
	if err != nil {
		return nil, nil, err
	}
	if i := bytes.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	}
	return head, tail, nil
}
