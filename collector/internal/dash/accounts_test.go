package dash

// The page's own tests (src/components/agents/limits.test.ts), ported: the
// same rows give the same accounts here as on the page.

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

var now = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

const hour = time.Hour

func iso(d time.Duration) *string {
	s := now.Add(d).Format(time.RFC3339Nano)
	return &s
}

func isoS(d time.Duration) string { return *iso(d) }

func f(v float64) *float64 { return &v }

func n(v int) *int { return &v }

func at(d time.Duration) time.Time { return now.Add(d) }

// base is limits.test.ts's base row.
func base() Row {
	return Row{AcctQ: "unknown", ObservedAt: isoS(-time.Minute), Label: "a@example.com"}
}

func claude(r Row) Row {
	r.Provider, r.Source = "anthropic", "claude-code"
	return r
}

func find(t *testing.T, accounts []Account, email string) Account {
	t.Helper()
	for _, a := range accounts {
		if a.Email == email {
			return a
		}
	}
	t.Fatalf("no account %s in %v", email, labels(accounts))
	return Account{}
}

func labels(accounts []Account) []string {
	out := make([]string, len(accounts))
	for i, a := range accounts {
		out[i] = a.Label
	}
	return out
}

func used(m *Meter) any {
	if m == nil || m.Used == nil {
		return nil
	}
	return *m.Used
}

func timeEq(t *testing.T, what string, got *time.Time, want time.Time) {
	t.Helper()
	if got == nil || !got.Equal(want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

// Plan-only accounts of independently verified logins stay apart.
func TestPlanOnlyAccounts(t *testing.T) {
	var rows []Row
	for _, l := range []string{"a", "b"} {
		r := base()
		r.ID, r.Provider, r.Source, r.Acct, r.AcctQ, r.QuotaSource, r.Window = l+l, "openai", "codex", "a_"+l+l, "recorded", "account-api", "plan"
		rows = append(rows, r)
	}
	accounts := Build(rows, now)
	if len(accounts) != 2 {
		t.Fatalf("accounts = %v", labels(accounts))
	}
	for _, a := range accounts {
		if a.Week != nil {
			t.Errorf("%s has a week", a.Key)
		}
	}
}

// A login switch removes the old login's email from fresh meter rows, but the
// persisted plan row still maps its account hash to the correct email.
func TestLabelRecovery(t *testing.T) {
	old := base()
	old.ID, old.Provider, old.Source, old.Acct, old.Window, old.Label, old.ObservedAt = "old-plan", "openai", "codex", "old", "plan", "old@example.com", isoS(-24*hour)
	meter := old
	meter.ID, meter.Label, meter.Window, meter.Plan, meter.UsedPercent, meter.ResetsAt, meter.ObservedAt = "old-meter", "", "week", "Pro", f(25), iso(24*hour), isoS(-time.Second)
	other := meter
	other.ID, other.Acct, other.Label = "new-meter", "new", "new@example.com"

	accounts := Build([]Row{old, meter, other}, now)
	if len(accounts) != 2 {
		t.Fatalf("accounts = %v", labels(accounts))
	}
	restored := find(t, accounts, "old@example.com")
	if used(restored.Week) != 25.0 || restored.Plan != "Pro" || !restored.ObservedAt.Equal(at(-time.Second)) {
		t.Errorf("restored = %+v", restored)
	}
	if meter.Label != "" {
		t.Error("input rows must not be changed")
	}
	// Same quota is not identity; missing hashes and conflicting labels
	// stay separate.
	noAcct := meter
	noAcct.Acct = ""
	conflict := old
	conflict.ID, conflict.Label = "conflict", "different@example.com"
	grok := meter
	grok.Provider, grok.Source = "xai", "grok-cli"
	for name, c := range map[string]struct {
		rows []Row
		want int
	}{
		"no hash":           {[]Row{old, noAcct}, 2},
		"conflicting label": {[]Row{old, conflict, meter}, 3},
		"other provider":    {[]Row{old, grok}, 2},
	} {
		if got := len(Build(c.rows, now)); got != c.want {
			t.Errorf("%s: %d accounts, want %d", name, got, c.want)
		}
	}
	// Once an updated collector is present, legacy Codex quota is not
	// relabelled as valid.
	attributed := other
	attributed.QuotaSource = "account-api"
	migrated := Build([]Row{old, meter, attributed}, now)
	if len(migrated) != 2 || find(t, migrated, "old@example.com").Week != nil || used(find(t, migrated, "new@example.com").Week) != 25.0 {
		t.Errorf("migrated = %v", labels(migrated))
	}
	timeline := meter
	timeline.QuotaSource = "login-timeline"
	refreshed := find(t, Build([]Row{old, timeline, attributed}, now), "old@example.com")
	if used(refreshed.Week) != 25.0 {
		t.Errorf("refreshed week = %v", used(refreshed.Week))
	}
	timeEq(t, "refreshed reset", refreshed.Week.ResetsAt, at(24*hour))
	// Two verified logins of one email are two accounts.
	a, b := meter, other
	a.Label, a.QuotaSource, b.Label, b.QuotaSource = "same@example.com", "account-api", "same@example.com", "account-api"
	independent := Build([]Row{a, b}, now)
	if len(independent) != 2 || independent[0].Key == independent[1].Key {
		t.Errorf("independent = %+v", labels(independent))
	}
}

// A stored "paused" from an older collector is not a block.
func TestPausedIsNotBlocked(t *testing.T) {
	s, w := claude(base()), claude(base())
	s.ID, s.Window, s.UsedPercent, s.ResetsAt, s.Status = "1", "session", f(0), iso(3*hour), "ok"
	w.ID, w.Window, w.UsedPercent, w.ResetsAt, w.Status = "2", "week", f(16), iso(90*hour), "paused"
	a := Build([]Row{s, w}, now)[0]
	if a.State != StateReady || used(a.Week) != 16.0 {
		t.Errorf("account = %s, week %v", a.State, used(a.Week))
	}
}

// A full session blocks until it resets; a later full week outranks it.
func TestBlockedBy(t *testing.T) {
	s, w := claude(base()), claude(base())
	s.ID, s.Window, s.UsedPercent, s.ResetsAt, s.Status = "1", "session", f(100), iso(2*hour), "full"
	w.ID, w.Window, w.UsedPercent, w.ResetsAt = "2", "week", f(40), iso(90*hour)
	a := Build([]Row{s, w}, now)[0]
	if a.State != StateBlocked || a.BlockedBy == nil || a.BlockedBy.Window != "session" {
		t.Fatalf("account = %s, %+v", a.State, a.BlockedBy)
	}
	w.UsedPercent, w.Status = f(100), "full"
	if got := Build([]Row{s, w}, now)[0].BlockedBy; got == nil || got.Window != "week" {
		t.Errorf("blocked by %+v, want the week", got)
	}
}

// A full week whose reset has passed is a full week again: 0% used, the
// next reset a week on, the passed one kept.
func TestWeekAfterItsReset(t *testing.T) {
	r := base()
	r.ID, r.Provider, r.Source, r.Window, r.UsedPercent, r.ResetsAt, r.Status = "1", "openai", "codex", "week", f(100), iso(-hour), "full"
	a := Build([]Row{r}, now)[0]
	if a.State != StateReady || used(WeeklyMeter(a)) != 0.0 || a.Week.Full {
		t.Fatalf("account = %s, %+v", a.State, a.Week)
	}
	timeEq(t, "passed", a.Week.PassedAt, at(-hour))
	timeEq(t, "next reset", a.Week.ResetsAt, at(-hour+7*24*hour))
	// Weeks later, the next reset still lies ahead; a reset exactly now
	// rolls a whole week on.
	timeEq(t, "weeks later", Build([]Row{r}, now.Add(20*24*hour))[0].Week.ResetsAt, at(-hour+21*24*hour))
	exact := r
	exact.ResetsAt = iso(0)
	timeEq(t, "reset now", Build([]Row{exact}, now)[0].Week.ResetsAt, at(7*24*hour))
	// It sorts above a week with some quota left, which sorts above one
	// used up.
	left := r
	left.ID, left.Acct, left.Label, left.UsedPercent, left.Status, left.ResetsAt = "2", "b", "b@example.com", f(40), "ok", iso(5*hour)
	gone := r
	gone.ID, gone.Acct, gone.Label, gone.ResetsAt = "3", "c", "c@example.com", iso(2*hour)
	var emails []string
	for _, a := range SortByAvailability(Build([]Row{gone, left, r}, now)) {
		emails = append(emails, a.Email)
	}
	if want := []string{"a@example.com", "b@example.com", "c@example.com"}; !slices.Equal(emails, want) {
		t.Errorf("order = %v, want %v", emails, want)
	}
}

// A full model-scoped week blocks that model only; it shows with its own
// reset, and past it is fully available again.
func TestScopedWeek(t *testing.T) {
	w, fable := claude(base()), claude(base())
	w.ID, w.Window, w.UsedPercent, w.ResetsAt = "1", "week", f(50), iso(90*hour)
	fable.ID, fable.Window, fable.Scope, fable.UsedPercent, fable.ResetsAt, fable.Status = "2", "week", "Fable", f(100), iso(90*hour), "full"
	a := Build([]Row{w, fable}, now)[0]
	if a.State != StateReady || len(a.Scoped) != 1 || !a.Scoped[0].Full {
		t.Fatalf("account = %s, scoped %+v", a.State, a.Scoped)
	}
	fable.UsedPercent, fable.ResetsAt, fable.Status = f(70), iso(30*hour), ""
	weeks := ScopedWeekMeters(Build([]Row{w, fable}, now)[0])
	if len(weeks) != 1 || weeks[0].Meter.Scope != "Fable" || used(weeks[0].Current) != 70.0 {
		t.Fatalf("scoped = %+v", weeks)
	}
	timeEq(t, "Fable reset", weeks[0].Current.ResetsAt, at(30*hour))
	later := ScopedWeekMeters(Build([]Row{w, fable}, now.Add(31*hour))[0])[0].Current
	if used(later) != 0.0 {
		t.Errorf("later = %v", used(later))
	}
	timeEq(t, "Fable next reset", later.ResetsAt, at(30*hour+7*24*hour))
}

// Plan-only accounts have no meter; internal tier codes are not plan names;
// newer reported plans outrank older ones whatever the row order.
func TestPlans(t *testing.T) {
	g, c := base(), claude(base())
	g.ID, g.Provider, g.Source, g.Window, g.Plan = "1", "xai", "grok-cli", "plan", "SuperGrok Heavy"
	c.ID, c.Window, c.Plan, c.UsedPercent, c.ResetsAt = "2", "week", "default_raven", f(3), iso(hour)
	accounts := Build([]Row{g, c}, now)
	if accounts[0].Provider != "anthropic" || accounts[1].Provider != "xai" || accounts[0].Plan != "" || accounts[1].State != StateUnknown || accounts[1].Plan != "SuperGrok Heavy" {
		t.Errorf("accounts = %+v", accounts)
	}
	old := base()
	old.ID, old.Provider, old.Source, old.Window, old.Plan, old.ObservedAt = "old-plan", "openai", "codex", "week", "Plus", isoS(-2*hour)
	recent := old
	recent.ID, recent.Window, recent.Plan, recent.ObservedAt = "new-plan", "session", "Pro", isoS(-hour)
	if Build([]Row{old, recent}, now)[0].Plan != "Pro" || Build([]Row{recent, old}, now)[0].Plan != "Pro" {
		t.Error("the newer plan does not win")
	}
	tier, none := old, old
	tier.Plan, none.Plan = "DEFAULT_RAVEN", ""
	if Build([]Row{tier}, now)[0].Plan != "" || Build([]Row{none}, now)[0].Plan != "" {
		t.Error("a tier code or no plan names a plan")
	}
}

// A real 0% reading counts; missing or invalid readings never do.
func TestZeroAndInvalidReadings(t *testing.T) {
	r := base()
	r.ID, r.Provider, r.Source, r.Window, r.UsedPercent, r.ResetsAt = "week", "openai", "codex", "week", f(0), iso(7*24*hour)
	zero := Build([]Row{r}, now)[0]
	if used(WeeklyMeter(zero)) != 0.0 || zero.State != StateReady {
		t.Errorf("zero = %s %v", zero.State, used(WeeklyMeter(zero)))
	}
	for _, change := range []func(*Row){
		func(r *Row) { r.UsedPercent = nil },
		func(r *Row) { r.UsedPercent = f(-1) },
		func(r *Row) { r.UsedPercent = f(101) },
		func(r *Row) { r.ObservedAt = "invalid" },
	} {
		c := r
		change(&c)
		a := Build([]Row{c}, now)[0]
		if WeeklyMeter(a) != nil || a.State != StateUnknown {
			t.Errorf("%+v: %s, %+v", c, a.State, WeeklyMeter(a))
		}
	}
}

// An explicit full status still blocks without a percentage; offset
// timestamps reset at the exact instant; a zone-less time is not read.
func TestFullAndTimeZones(t *testing.T) {
	r := claude(base())
	zoned := "2026-10-01T22:00:00+09:00"
	r.ID, r.Window, r.Status, r.ResetsAt = "full", "week", "full", &zoned
	full := Build([]Row{r}, now)[0]
	if full.State != StateBlocked || WeeklyMeter(full) != nil {
		t.Fatalf("full = %s", full.State)
	}
	timeEq(t, "blocked until", full.BlockedBy.ResetsAt, at(hour))
	if Build([]Row{r}, now.Add(hour))[0].State != StateReady {
		t.Error("still blocked at its reset")
	}
	local := "2026-10-01T20:00:00"
	u := r
	u.ResetsAt, u.Status, u.UsedPercent = &local, "ok", f(25)
	unparsed := Build([]Row{u}, now)[0]
	if unparsed.Week.ResetsAt != nil || used(WeeklyMeter(unparsed)) != 25.0 {
		t.Errorf("unparsed = %+v", unparsed.Week)
	}
}

// New row ids, plan changes, machine account ids and email case keep one
// account.
func TestOneAccountAcrossMachines(t *testing.T) {
	r := base()
	r.ID, r.Provider, r.Source, r.Acct, r.Window, r.UsedPercent, r.ResetsAt = "old-row", "openai", "codex", "machine-a-account", "week", f(20), iso(90*hour)
	u := r
	u.ID, u.Acct, u.Label, u.Plan, u.ObservedAt = "new-row", "machine-b-account", " A@Example.COM ", "Pro", isoS(-time.Second)
	if Build([]Row{r}, now)[0].Key != Build([]Row{u}, now)[0].Key || len(Build([]Row{r, u}, now)) != 1 {
		t.Error("one account became two")
	}
}

// One email (one login) that is a Team seat and a personal Max plan is two
// accounts, each with its own plan, organisation and meters.
var (
	team = func() Row {
		r := claude(base())
		r.ID, r.Acct, r.Window, r.Label, r.Name, r.Plan, r.Org, r.OrgKind, r.UsedPercent, r.ResetsAt =
			"t-week", "a_1111111111111111", "week", "pat@example.com", "Example Team", "Team", "a_00000000000000e1", "team", f(97), iso(30*hour)
		return r
	}()
	personal = func() Row {
		r := team
		r.ID, r.Name, r.Plan, r.Org, r.OrgKind, r.UsedPercent, r.ResetsAt = "p-week", "Pat Example", "Max (20x)", "a_00000000000000e2", "personal", f(23), iso(100*hour)
		return r
	}()
)

func TestTeamSeatAndPersonalPlan(t *testing.T) {
	session := team
	session.ID, session.Window, session.UsedPercent, session.Status, session.ResetsAt = "t-session", "session", f(100), "full", iso(2*hour)
	accounts := Build([]Row{team, session, personal}, now)
	if got := labels(accounts); !slices.Equal(got, []string{"pat@example.com · Max (20x)", "pat@example.com · Team"}) {
		t.Fatalf("labels = %v", got)
	}
	max, seat := accounts[0], accounts[1]
	if used(max.Week) != 23.0 || used(seat.Week) != 97.0 || max.State != StateReady || seat.State != StateBlocked {
		t.Errorf("meters: %v %v %s %s", used(max.Week), used(seat.Week), max.State, seat.State)
	}
	if max.Org != "Pat Example" || seat.Org != "Example Team" || max.OrgKind != "personal" || seat.OrgKind != "team" || max.Key == seat.Key {
		t.Errorf("organisations: %+v / %+v", max, seat)
	}
	if seat.OrgID != "a_00000000000000e1" {
		t.Errorf("org id = %q", seat.OrgID)
	}
	// Without a plan the organisation tells them apart.
	unnamed := team
	unnamed.Plan = ""
	if got := Build([]Row{unnamed}, now)[0].Label; got != "pat@example.com · Example Team" {
		t.Errorf("label = %q", got)
	}
	// Two Team organisations of one email are two accounts; a personal
	// plan's upgrade, or a Team's rename, is the same account.
	other := team
	other.ID, other.Name, other.Org = "t2", "Other Team", "a_00000000000000e3"
	if len(Build([]Row{team, other}, now)) != 2 {
		t.Error("two Teams became one")
	}
	upgrade := personal
	upgrade.ID, upgrade.Plan, upgrade.Name, upgrade.ObservedAt = "p2", "Max (5x)", "Renamed", isoS(-2*time.Minute)
	if got := Build([]Row{personal, upgrade}, now); len(got) != 1 || got[0].Key != max.Key {
		t.Errorf("upgrade = %v", labels(got))
	}
	renamed := team
	renamed.ID, renamed.Name, renamed.ObservedAt = "t-renamed", "Renamed Team", isoS(-time.Second)
	if got := Build([]Row{team, renamed}, now); len(got) != 1 || got[0].Key != Build([]Row{team}, now)[0].Key {
		t.Errorf("rename = %v", labels(got))
	}
}

// Rows from an older collector (no organisation) while machines run mixed
// versions, for the same login.
func TestLegacyRows(t *testing.T) {
	old := func(change func(*Row)) Row {
		r := claude(base())
		r.ID, r.Acct, r.Window, r.Label, r.UsedPercent, r.ResetsAt = "old-week", team.Acct, "week", "pat@example.com", f(40), iso(30*hour)
		if change != nil {
			change(&r)
		}
		return r
	}
	lbl := func(rows ...Row) []string { return labels(Build(rows, now)) }
	both := []string{"pat@example.com · Max (20x)", "pat@example.com · Team"}

	// An old collector on the Team seat while a new one is on the personal
	// plan: the Team keeps its own line.
	oldWeek := old(func(r *Row) { r.Name, r.Plan, r.ObservedAt = "Example Team", "Team", isoS(-2*hour) })
	oldSession := old(func(r *Row) {
		r.ID, r.Window, r.Name, r.Plan, r.UsedPercent, r.ResetsAt = "old-session", "session", "Example Team", "Team", f(10), iso(hour)
	})
	mixed := Build([]Row{oldWeek, oldSession, personal}, now)
	if !slices.Equal(labels(mixed), both) || used(mixed[0].Week) != 23.0 || mixed[0].Session != nil || used(mixed[1].Week) != 40.0 || used(mixed[1].Session) != 10.0 {
		t.Errorf("mixed = %v", labels(mixed))
	}
	// An old collector elsewhere, same Team seat, newer readings: it joins
	// the Team account; an older reading of a window it has newer is left out.
	newer := old(func(r *Row) {
		r.Name, r.Plan, r.UsedPercent, r.ObservedAt = "Example Team", "Team", f(99), isoS(-time.Second)
	})
	joined := Build([]Row{newer, team, personal}, now)
	if !slices.Equal(labels(joined), both) || used(joined[1].Week) != 99.0 || joined[1].OrgKind != "team" {
		t.Errorf("joined = %v %v", labels(joined), used(joined[1].Week))
	}
	stale := newer
	stale.ObservedAt = isoS(-hour)
	if got := used(Build([]Row{stale, team}, now)[0].Week); got != 97.0 {
		t.Errorf("stale week = %v", got)
	}
	// Upgrade: the personal plan's valid week, read by the old collector
	// before the switch to the Team seat, stays.
	before := old(func(r *Row) {
		r.Name, r.Plan, r.UsedPercent, r.ObservedAt, r.ResetsAt = "Pat Example", "Max (20x)", f(55), isoS(-3*hour), iso(90*hour)
	})
	upgraded := Build([]Row{before, team}, now)
	if !slices.Equal(labels(upgraded), both) || used(upgraded[0].Week) != 55.0 || used(upgraded[1].Week) != 97.0 {
		t.Errorf("upgraded = %v", labels(upgraded))
	}
	if got := lbl(before, team, personal); !slices.Equal(got, both) {
		t.Errorf("with the personal plan = %v", got)
	}
	// A Team row must name the same organisation to join it.
	if got := lbl(old(func(r *Row) { r.Name, r.Plan = "Other Team", "Team" }), team); !slices.Equal(got, []string{"pat@example.com · Team", "pat@example.com · Team · organisation unknown"}) {
		t.Errorf("other Team = %v", got)
	}
	// An old row naming no plan says its organisation is unknown; an old
	// Team row with no plan joins by name.
	if got := lbl(old(nil), team); !slices.Equal(got, []string{"pat@example.com · organisation unknown", "pat@example.com · Team"}) {
		t.Errorf("no plan = %v", got)
	}
	if got := lbl(old(func(r *Row) { r.Name, r.ObservedAt = "Example Team", isoS(-time.Second) }), team); !slices.Equal(got, []string{"pat@example.com · Team"}) {
		t.Errorf("by name = %v", got)
	}
	// A bare plan row adds nothing; an extra-usage row (no reset) whose plan
	// matches nothing is a leftover.
	if got := lbl(old(func(r *Row) { r.Window, r.UsedPercent, r.ResetsAt = "plan", nil, nil }), team); !slices.Equal(got, []string{"pat@example.com · Team"}) {
		t.Errorf("bare plan = %v", got)
	}
	if got := lbl(old(func(r *Row) {
		r.ID, r.Window, r.Plan, r.UsedPercent, r.ResetsAt = "old-extra", "extra", "Pro", f(12), nil
	}), team); !slices.Equal(got, []string{"pat@example.com · Team"}) {
		t.Errorf("extra = %v", got)
	}
	// Another login's old rows are untouched, and old rows of one email
	// still merge across machines.
	legacy := old(func(r *Row) { r.ID, r.ObservedAt = "legacy", isoS(-2*hour) })
	elsewhere := old(func(r *Row) {
		r.ID, r.Acct, r.Window, r.ResetsAt = "elsewhere", "a_2222222222222222", "session", iso(hour)
	})
	merged := Build([]Row{legacy, elsewhere}, now)
	if len(merged) != 1 || merged[0].OrgKind != "" || merged[0].Label != "pat@example.com" {
		t.Errorf("merged = %v", labels(merged))
	}
}

// A full meter that never said when it resets stops blocking once a whole
// window has passed since the reading.
func TestFullWithoutReset(t *testing.T) {
	r := claude(base())
	r.ID, r.Window, r.UsedPercent, r.Status, r.ObservedAt = "full", "session", f(100), "full", isoS(-4*hour)
	if Build([]Row{r}, now)[0].State != StateBlocked {
		t.Error("not blocked")
	}
	later := Build([]Row{r}, now.Add(2*hour))[0]
	if later.State != StateUnknown || !later.Session.Lapsed {
		t.Errorf("later = %s %+v", later.State, later.Session)
	}
	w := r
	w.Window, w.ObservedAt = "week", isoS(-6*24*hour)
	if Build([]Row{w}, now)[0].State != StateBlocked || Build([]Row{w}, now.Add(25*hour))[0].State != StateUnknown {
		t.Error("the week does not lapse after a week")
	}
	// A window of unknown length keeps its reading, and so does a source
	// whose windows of that name vary in length.
	odd := r
	odd.Window, odd.ObservedAt = "90m", isoS(-30*24*hour)
	if !Build([]Row{odd}, now)[0].Scoped[0].Full {
		t.Error("a window of unknown length lapsed")
	}
	codex := w
	codex.Provider, codex.Source = "openai", "codex"
	if Build([]Row{codex}, now.Add(25*hour))[0].State != StateBlocked {
		t.Error("a Codex week lapsed by length")
	}
}

// The reset countdown is always to the minute, with no zero days.
func TestResetClock(t *testing.T) {
	for d, want := range map[time.Duration]string{
		(2*1440 + 6*60 + 12) * time.Minute: "2d 6h 12m",
		(2*1440 + 5) * time.Minute:         "2d 0h 5m",
		(6*60 + 29) * time.Minute:          "6h 29m",
		29 * time.Minute:                   "29m",
		10 * time.Second:                   "1m",
		-time.Hour:                         "0m",
	} {
		if got := ResetClock(d); got != want {
			t.Errorf("ResetClock(%v) = %q, want %q", d, got, want)
		}
	}
}

// A provider's accounts: quota left, most first; then none left, soonest
// reset first; then no weekly reading.
func TestSortByAvailability(t *testing.T) {
	acct := func(key string, u float64, resetH time.Duration, full bool) Account {
		r := at(resetH * hour)
		return Account{Key: key, Week: &Meter{Used: f(u), Full: full, ResetsAt: &r, ObservedAt: at(-time.Minute)}}
	}
	var order []string
	for _, a := range SortByAvailability([]Account{
		acct("empty-late", 100, 54, true), acct("some", 63, 100, false), {Key: "none"},
		acct("empty-soon", 100, 6, true), acct("most", 10, 120, false),
	}) {
		order = append(order, a.Key)
	}
	if want := []string{"most", "some", "empty-soon", "empty-late", "none"}; !slices.Equal(order, want) {
		t.Errorf("order = %v, want %v", order, want)
	}
}

// An account carries its payer from the owner's limits rows.
func TestPayer(t *testing.T) {
	payer := &Payer{Code: "ACME", Name: "Acme", Retired: true}
	p, w := claude(base()), claude(base())
	p.ID, p.Window, p.Plan, p.Payer = "p", "plan", "max", payer
	w.ID, w.Window, w.UsedPercent, w.ResetsAt = "q", "week", f(10), iso(hour)
	a := Build([]Row{p, w}, now)[0]
	if a.Payer == nil || *a.Payer != *payer {
		t.Errorf("payer = %+v", a.Payer)
	}
}

// Held limit resets and the plan's API credit are not meters: they never
// become a gauge or block an account. The newest reading of each kind of
// reset counts; none left, or expired, is left out.
func TestResetsAndCredit(t *testing.T) {
	row := func(id, window string, change func(*Row)) Row {
		r := claude(base())
		r.ID, r.Window = id, window
		change(&r)
		return r
	}
	week := row("a", "week", func(r *Row) { r.UsedPercent, r.ResetsAt = f(40), iso(3*24*hour) })
	a := Build([]Row{
		week,
		row("b", "resets", func(r *Row) {
			r.Scope, r.Count, r.ResetsAt, r.ObservedAt = "Weekly", n(5), iso(9*24*hour), isoS(-2*hour)
		}),
		row("c", "resets", func(r *Row) { r.Scope, r.Count, r.ResetsAt, r.ObservedAt = "Weekly", n(2), iso(9*24*hour), isoS(-hour) }),
		row("d", "resets", func(r *Row) { r.Scope, r.Count, r.ResetsAt = "Fable", n(1), iso(2*24*hour) }),
		row("e", "resets", func(r *Row) { r.Scope, r.Count = "Session", n(0) }),
		row("f", "resets", func(r *Row) { r.Scope, r.Count, r.ResetsAt = "Full", n(3), iso(-hour) }),
		row("1", "credit", func(r *Row) {
			r.Remaining, r.Total, r.Currency, r.ResetsAt = f(19999), f(20000), "USD", iso(30*24*hour)
		}),
	}, now)[0]
	var got [][2]any
	for _, h := range a.Resets {
		got = append(got, [2]any{h.Kind, h.Count})
	}
	if want := [][2]any{{"Fable", 1}, {"Weekly", 2}}; !reflect.DeepEqual(got, want) || ResetCount(a) != 3 {
		t.Errorf("resets = %v (%d)", got, ResetCount(a))
	}
	if a.Credit == nil || a.Credit.Remaining != 19999 || a.Credit.Total == nil || *a.Credit.Total != 20000 || a.Credit.Currency != "USD" {
		t.Errorf("credit = %+v", a.Credit)
	}
	if len(a.Scoped) != 0 || a.State != StateReady || used(a.Week) != 40.0 {
		t.Errorf("meters = %d scoped, %s, %v", len(a.Scoped), a.State, used(a.Week))
	}

	// An expired credit, and a reading without an amount, show nothing.
	lapsed := Build([]Row{week, row("1", "credit", func(r *Row) { r.Remaining, r.Total, r.ResetsAt = f(500), f(20000), iso(-hour) })}, now)[0]
	if lapsed.Credit != nil || len(lapsed.Resets) != 0 {
		t.Errorf("lapsed = %+v %+v", lapsed.Credit, lapsed.Resets)
	}
	if bare := Build([]Row{row("1", "credit", func(*Row) {})}, now)[0]; bare.Credit != nil {
		t.Errorf("bare credit = %+v", bare.Credit)
	}

	// What the Console says is left shows in place of the plan's monthly
	// amount, which it carries; a later reading signed out of the Console
	// shows the monthly amount again, saying so.
	monthly := func(status string, at time.Duration) Row {
		return row("m", "credit", func(r *Row) {
			r.Scope, r.Status, r.Remaining, r.Total, r.Currency, r.ResetsAt, r.ObservedAt = "monthly", status, f(20000), f(20000), "USD", iso(9*24*hour), isoS(at)
		})
	}
	left := row("l", "credit", func(r *Row) {
		r.Scope, r.Remaining, r.Total, r.Currency, r.ResetsAt, r.ObservedAt = "left", f(12345), f(20000), "USD", iso(8*24*hour), isoS(-hour)
	})
	c := Build([]Row{week, monthly("", -hour), left}, now)[0].Credit
	if c == nil || c.Monthly || c.ConsoleSignedOut || c.Remaining != 12345 || *c.Total != 20000 || c.Plan == nil || c.Plan.Amount != 20000 ||
		c.Plan.NextGrantAt == nil || !c.Plan.NextGrantAt.Equal(*parseTimeP(iso(9*24*hour))) {
		t.Errorf("left = %+v", c)
	}
	old := left
	old.ObservedAt = isoS(-5 * hour)
	c = Build([]Row{week, monthly("console-signed-out", -hour/2), old}, now)[0].Credit
	if c == nil || !c.Monthly || !c.ConsoleSignedOut || c.Remaining != 20000 || c.Plan != nil {
		t.Errorf("signed out since = %+v", c)
	}
	// Another machine signed out of the Console while what is left is fresh:
	// the machine signed in there still speaks.
	if c = Build([]Row{week, monthly("console-signed-out", -hour/2), left}, now)[0].Credit; c == nil || c.Monthly || c.Remaining != 12345 {
		t.Errorf("signed out elsewhere = %+v", c)
	}
	// Signed out before the Console answered: what is left stands.
	if c = Build([]Row{week, monthly("console-signed-out", -2*hour), left}, now)[0].Credit; c == nil || c.Monthly || c.Remaining != 12345 {
		t.Errorf("signed out before = %+v", c)
	}
	if c = Build([]Row{week, monthly("console-signed-out", -hour)}, now)[0].Credit; c == nil || !c.ConsoleSignedOut {
		t.Errorf("never signed in = %+v", c)
	}
	// The machine whose Console said what is left now has another account's
	// there (collector 0.4.59): its last figures come marked signed out, and
	// the cell asks for the Console; a later reading on any machine speaks
	// again, with that machine's name.
	if c = Build([]Row{week, left}, now)[0].Credit; c == nil || c.Machine != "" {
		t.Errorf("left without a machine = %+v", c)
	}
	gone := left
	gone.Status, gone.ObservedAt, gone.Detail = "console-signed-out", isoS(-hour/2), "STUDIO"
	if c = Build([]Row{week, monthly("", -hour), gone}, now)[0].Credit; c == nil || !c.Monthly || !c.ConsoleSignedOut || c.Machine != "" {
		t.Errorf("gone from the Console = %+v", c)
	}
	if c = Build([]Row{week, gone}, now)[0].Credit; c != nil {
		t.Errorf("gone, no monthly amount = %+v", c)
	}
	back := left
	back.ID, back.ObservedAt, back.Detail = "l2", isoS(-hour/4), "MINI"
	if c = Build([]Row{week, monthly("", -hour), gone, back}, now)[0].Credit; c == nil || c.Monthly || c.ConsoleSignedOut || c.Remaining != 12345 || c.Machine != "MINI" {
		t.Errorf("read again on another machine = %+v", c)
	}
	// Codex names its resets in detail; Claude Code's own record only says
	// that one or more is held.
	cw, cr := base(), base()
	cw.ID, cw.Provider, cw.Source, cw.Label, cw.Window, cw.UsedPercent, cw.ResetsAt = "2", "openai", "codex", "owner@example.com", "week", f(5), iso(24*hour)
	cr.ID, cr.Provider, cr.Source, cr.Label, cr.Window, cr.Detail, cr.Count, cr.ResetsAt = "3", "openai", "codex", "owner@example.com", "resets", "Full reset", n(2), iso(9*24*hour)
	codex := Build([]Row{cw, cr}, now)[0]
	if len(codex.Resets) != 1 || codex.Resets[0].Kind != "Full reset" || codex.Resets[0].Count != 2 || codex.Resets[0].AtLeast {
		t.Errorf("codex resets = %+v", codex.Resets)
	}
	timeEq(t, "codex expiry", codex.Resets[0].ExpiresAt, at(9*24*hour))
	someRow := row("4", "resets", func(r *Row) { r.Count, r.Status = n(1), "some" })
	some := Build([]Row{week, someRow}, now)[0]
	if len(some.Resets) != 1 || some.Resets[0].Kind != "" || some.Resets[0].Count != 1 || !some.Resets[0].AtLeast || some.Resets[0].ExpiresAt != nil {
		t.Errorf("some = %+v", some.Resets)
	}
	if some.State != Build([]Row{week}, now)[0].State {
		t.Error("a held reset changed the state")
	}
	// The Claude website's list names each kind: it replaces "one or more",
	// even when that record is newer.
	newerSome := someRow
	newerSome.ObservedAt = isoS(0)
	listed := Build([]Row{
		week, newerSome,
		row("5", "resets", func(r *Row) { r.Scope, r.Count, r.ResetsAt, r.ObservedAt = "Fable", n(2), iso(96*24*hour), isoS(-hour) }),
		row("6", "resets", func(r *Row) { r.Scope, r.Count, r.ResetsAt, r.ObservedAt = "Weekly", n(1), iso(8*24*hour), isoS(-hour) }),
	}, now)[0]
	got = nil
	for _, h := range listed.Resets {
		got = append(got, [2]any{h.Kind, h.AtLeast})
	}
	if want := [][2]any{{"Weekly", false}, {"Fable", false}}; !reflect.DeepEqual(got, want) {
		t.Errorf("listed = %v", got)
	}
	// A list read for an account Claude Code is not signed in to on that
	// machine carries the organisation's hash but not its kind: it joins the
	// login's line for that organisation.
	seat := func(id string, change func(*Row)) Row {
		return row(id, "week", func(r *Row) {
			r.Acct, r.Label = "a_7777777777777777", "seat@example.com"
			change(r)
		})
	}
	joined := Build([]Row{
		seat("a", func(r *Row) {
			r.UsedPercent, r.ResetsAt, r.Org, r.OrgKind, r.Plan = f(40), iso(3*24*hour), "o_personal", "personal", "Max (20x)"
		}),
		seat("b", func(r *Row) {
			r.UsedPercent, r.ResetsAt, r.Org, r.OrgKind, r.Name, r.Plan = f(10), iso(3*24*hour), "o_team", "team", "Example Org", "Team"
		}),
		seat("c", func(r *Row) {
			r.Window, r.Scope, r.Count, r.ResetsAt, r.Org = "resets", "Weekly", n(2), iso(8*24*hour), "o_team"
		}),
		// The plan's API credit from the same reading joins the same line.
		seat("d", func(r *Row) {
			r.Window, r.Scope, r.Remaining, r.Total, r.Currency, r.ResetsAt, r.Org = "credit", "monthly", f(20000), f(20000), "USD", iso(10*24*hour), "o_team"
		}),
	}, now)
	counts, credit := map[string]int{}, map[string]int64{}
	for _, a := range joined {
		counts[a.OrgKind] = ResetCount(a)
		if a.Credit != nil {
			credit[a.OrgKind] = a.Credit.Remaining
		}
	}
	if len(joined) != 2 || counts["personal"] != 0 || counts["team"] != 2 || len(credit) != 1 || credit["team"] != 20000 {
		t.Errorf("joined = %v, credit %v", counts, credit)
	}
}

// Who reads an account's resets from the Claude website: one reader per
// machine, the newest of each; a reader row adds no reset; a machine that
// stopped reading is left out; signed out, or quiet for over three hours, it
// no longer reads.
func TestReaders(t *testing.T) {
	week := claude(base())
	week.ID, week.Window, week.UsedPercent, week.ResetsAt = "a", "week", f(40), iso(3*24*hour)
	reader := func(id, machine, status string, ago time.Duration) Row {
		r := claude(base())
		r.ID, r.Window, r.Scope, r.Count, r.Detail, r.Status, r.ObservedAt = id, "resets", ReaderScope, n(0), machine, status, isoS(-ago)
		return r
	}
	weekly := claude(base())
	weekly.ID, weekly.Window, weekly.Scope, weekly.Count, weekly.ResetsAt, weekly.ObservedAt = "6", "resets", "Weekly", n(1), iso(8*24*hour), isoS(-hour)
	watched := Build([]Row{
		week,
		reader("7", "STUDIO", "ok", 4*hour),
		reader("8", "STUDIO", "ok", hour),
		reader("9", "LAPTOP", "signed-out", hour),
		reader("b", "OLDPC", "removed", hour),
		reader("c", "MINI", "ok", 4*hour),
		weekly,
	}, now)[0]
	var got [][2]string
	for _, r := range watched.Readers {
		got = append(got, [2]string{r.Machine, r.State})
	}
	if want := [][2]string{{"STUDIO", ReaderOK}, {"LAPTOP", ReaderSignedOut}, {"MINI", ReaderStale}}; !reflect.DeepEqual(got, want) {
		t.Errorf("readers = %v", got)
	}
	if len(watched.Resets) != 1 || watched.Resets[0].Kind != "Weekly" || watched.Resets[0].Count != 1 {
		t.Errorf("resets = %+v", watched.Resets)
	}
	// A reader that read the account and found nothing still replaces
	// Claude Code's "one or more".
	some := claude(base())
	some.ID, some.Window, some.Count, some.Status, some.ObservedAt = "4", "resets", n(1), "some", isoS(0)
	none := Build([]Row{some, reader("7", "STUDIO", "ok", hour)}, now)[0]
	if len(none.Resets) != 0 || len(none.Readers) != 1 {
		t.Errorf("none = %+v %+v", none.Resets, none.Readers)
	}
	// A sign-in under way is a reader that does not read yet: the state that
	// says most first; a reading on any machine still wins; a status no
	// collector sends yet counts as a failure.
	open := Build([]Row{week, reader("0", "STUDIO", "window-open", 10*time.Minute), reader("1", "MINI", "blocked", hour), reader("2", "TOWER", "something-new", hour)}, now)[0]
	got = nil
	for _, r := range open.Readers {
		got = append(got, [2]string{r.Machine, r.State})
	}
	if want := [][2]string{{"STUDIO", ReaderWindowOpen}, {"MINI", ReaderBlocked}, {"TOWER", ReaderError}}; !reflect.DeepEqual(got, want) {
		t.Errorf("under way = %v", got)
	}
	read := Build([]Row{week, reader("0", "STUDIO", "blocked", hour), reader("1", "MINI", "ok", hour)}, now)[0]
	if read.Readers[0].State != ReaderOK || read.Readers[1].State != ReaderBlocked {
		t.Errorf("read = %+v", read.Readers)
	}
	quiet := Build([]Row{week, reader("0", "STUDIO", "window-open", 4*hour)}, now)[0]
	if quiet.Readers[0].State != ReaderStale {
		t.Errorf("quiet = %+v", quiet.Readers)
	}
}

func TestMoney(t *testing.T) {
	for _, c := range []struct {
		minor    int64
		currency string
		want     string
	}{
		{19999, "USD", "$199.99"},
		{20000, "USD", "$200"},
		{841205, "USD", "$8,412.05"},
		{125000000, "GBP", "£1,250,000"},
		{1250, "EUR", "€12.50"},
		{1250, "XYZ", "12.50 XYZ"},
		{0, "USD", "$0"},
		{-150, "USD", "-$1.50"},
	} {
		if got := Money(c.minor, c.currency); got != c.want {
			t.Errorf("Money(%d, %s) = %q, want %q", c.minor, c.currency, got, c.want)
		}
	}
}

// The page's sort order: providers in order, then by email as the browser
// sorts it.
func TestLocaleCompare(t *testing.T) {
	sorted := []string{"", "a@example.com", "A@example.com", "a1@example.com", "b@example.com", "Bob@example.com", "pat@example.com · Max (20x)", "pat@example.com · Team"}
	for i := range sorted {
		for j := range sorted {
			got, want := localeCompare(sorted[i], sorted[j]), i-j
			if (got < 0) != (want < 0) || (got == 0) != (want == 0) {
				t.Errorf("localeCompare(%q, %q) = %d", sorted[i], sorted[j], got)
			}
		}
	}
	g, c, o := base(), claude(base()), base()
	g.ID, g.Provider, g.Source, g.Window = "g", "xai", "grok-cli", "plan"
	c.ID, c.Window, c.Label = "c", "plan", "z@example.com"
	o.ID, o.Provider, o.Source, o.Window = "o", "openai", "codex", "plan"
	var providers []string
	for _, a := range Build([]Row{g, o, c}, now) {
		providers = append(providers, a.Provider)
	}
	if want := []string{"anthropic", "openai", "xai"}; !slices.Equal(providers, want) {
		t.Errorf("providers = %v", providers)
	}
}
