package dash

// The page's accounts (limits.ts buildAccounts and the helpers its lines are
// drawn with): one account per provider, email and organisation, each with
// its meters, held resets, the machines that read them, its API credit and
// who pays. Kept in step with limits.ts: a change there is made here too,
// and the tests here are its own tests, ported.

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Account states (limits.ts AccountState).
const (
	StateReady   = "ready"
	StateBlocked = "blocked"
	StateUnknown = "unknown"
)

// ReaderScope is the scope of a "resets" row that says a machine reads the
// account's resets from the Claude website (limits.ts READER_SCOPE).
const ReaderScope = "reader"

// Reader states, the one that says most about an account first
// (limits.ts ReaderState). A status no collector sends yet counts as
// ReaderError; ReaderStale is a reader with no attempt for longer than
// ReaderStaleAfter.
const (
	ReaderOK           = "ok"
	ReaderWindowOpen   = "window-open"
	ReaderReading      = "reading"
	ReaderWrongAccount = "wrong-account"
	ReaderBlocked      = "blocked"
	ReaderError        = "error"
	ReaderNotSignedIn  = "not-signed-in"
	ReaderSignedOut    = "signed-out"
	ReaderStale        = "stale"
)

// ReaderStaleAfter: a reader reads hourly, so three hours without an
// attempt means it has stopped (limits.ts READER_STALE_MS).
const ReaderStaleAfter = 3 * time.Hour

var readerRank = map[string]int{
	ReaderOK: 0, ReaderWindowOpen: 1, ReaderReading: 2, ReaderWrongAccount: 3, ReaderBlocked: 4,
	ReaderError: 5, ReaderNotSignedIn: 6, ReaderSignedOut: 7, ReaderStale: 8,
}

// ToolLabel names a source's tool (limits.ts TOOL_LABEL).
var ToolLabel = map[string]string{
	"claude-code": "Claude",
	"codex":       "Codex",
	"grok-cli":    "Grok",
	"cursor":      "Cursor",
	"gemini-cli":  "Gemini",
	"antigravity": "Antigravity",
}

// ProviderOrder is the order the page lists providers in (limits.ts
// PROVIDER_ORDER); any other provider comes after them.
var ProviderOrder = []string{"anthropic", "openai", "xai", "cursor", "google"}

const week = 7 * 24 * time.Hour

// windowLength is how long a window lasts, by source and window, for a
// reading that never said when it resets: only where the length is known
// (Claude Code's 5-hour session and 7-day week). Codex maps windows of other
// lengths to the same names, so its readings are left alone (limits.ts
// WINDOW_MS).
var windowLength = map[string]time.Duration{
	"claude-code|session": 5 * time.Hour, "claude-code|week": week,
	"antigravity|session": 5 * time.Hour, "antigravity|week": week,
}

// sideWindows are not meters: they never become a gauge or block an account
// (limits.ts SIDE_WINDOWS).
var sideWindows = map[string]bool{"plan": true, "extra": true, "resets": true, "credit": true}

// Meter is one plan window as the page reads it (limits.ts Meter).
type Meter struct {
	Key, Window, Scope, Detail string
	// Used is the percent used at the reading; nil when the tool wrote none.
	Used       *float64
	ResetsAt   *time.Time
	ObservedAt time.Time
	// Lapsed: the window has reset since the reading, so the reading no
	// longer says how much is used. Full: used up and not reset yet.
	Lapsed, Full bool
	// PassedAt: a weekly reset the reading named has passed (owner
	// direction 2026-10-11), so the week starts again full: Used is 0,
	// ResetsAt the next reset (the passed one a whole number of weeks on)
	// and PassedAt the one that passed. The next reading replaces it.
	PassedAt *time.Time
}

// Held is the limit resets of one kind an account holds and has not used
// (limits.ts HeldResets).
type Held struct {
	// Kind is what it refills as the provider names it ("Full reset",
	// "Weekly", "Fable"); "" when it gave no name.
	Key, Kind string
	Count     int
	// AtLeast: the reader knows only that one or more is held (status
	// "some": Claude Code's own record).
	AtLeast bool
	// ExpiresAt is when the first of them expires; nil when the provider
	// gave no date.
	ExpiresAt  *time.Time
	ObservedAt time.Time
}

// Reader is a machine that reads an account's resets from the Claude
// website, and how that stands (limits.ts ResetReader).
type Reader struct {
	Machine, State string
	At             time.Time
}

// Credit is the API credit that comes with a plan (limits.ts ApiCredit).
type Credit struct {
	Key string
	// Remaining and Total are in the currency's minor units (cents).
	Remaining int64
	Total     *int64
	Currency  string
	// ExpiresAt: unused credit lapses then and the next one is granted.
	ExpiresAt  *time.Time
	ObservedAt time.Time
	// Machine is the machine whose Chrome read what is left from the
	// Console (its row's detail, collector 0.4.59); "" when not said.
	Machine string
	// Monthly: the plan's monthly credit as claude.ai's billing page shows
	// it (scope "monthly"): Remaining is the month's amount, not what is
	// left of it.
	Monthly bool
	// ConsoleSignedOut: Monthly, and the collector's profile for the account
	// is not signed in to the Console, so what is left is not known (status
	// "console-signed-out", collector 0.4.49).
	ConsoleSignedOut bool
	// Plan: what is left as the Console says it (scope "left"), with the
	// plan's monthly amount and its next grant, when known.
	Plan *CreditPlan
}

// CreditPlan is the plan's monthly API credit beside what is left of it.
type CreditPlan struct {
	Amount      int64
	NextGrantAt *time.Time
}

// Extra is pay-as-you-go use past the plan, when the tool reports it.
type Extra struct {
	Enabled bool
	Detail  string
}

// Account is one line of the page (limits.ts Account, without what only
// the page's browser uses: its project meter and tracking keys).
type Account struct {
	Key, Acct, Provider, Tool, Email, Plan, Org string
	// OrgKind is team, enterprise or personal ("" for rows from before the
	// collector reported organisations); OrgID the hashed organisation.
	OrgKind, OrgID string
	// Identity is the provider and email (else acct or source); Label
	// "email · plan", or "email · organisation" without a plan.
	Identity, Label string
	// Session and Week are the unscoped 5-hour and weekly windows; Scoped
	// the model-scoped ones (a week limited to one model).
	Session, Week *Meter
	Scoped        []Meter
	Extra         *Extra
	// Resets are the unused limit resets it holds, soonest expiry first;
	// Readers the machines that read them from the Claude website, best
	// first; Credit its plan's API credit while it has not expired.
	Resets     []Held
	Readers    []Reader
	Credit     *Credit
	ObservedAt time.Time
	State      string
	// BlockedBy is the window that blocks (the one that comes back last).
	BlockedBy *Meter
	Payer     *Payer
}

// ScopedWeek is a model-scoped week with its current reading (nil once its
// reset has passed: full again until a new reading).
type ScopedWeek struct {
	Meter   Meter
	Current *Meter
}

// zoned: API timestamps carry a timezone; a zone-less value is never read
// in this machine's timezone (limits.ts time()).
var zoned = regexp.MustCompile(`(?i)(?:Z|[+-]\d{2}:\d{2})$`)

// parseTime is limits.ts time(): nil for an empty, zone-less or unreadable
// timestamp.
func parseTime(s string) *time.Time {
	if s == "" || !zoned.MatchString(s) {
		return nil
	}
	// A browser reads a lower-case t and z too.
	u := strings.ToUpper(s)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00"} {
		if t, err := time.Parse(layout, u); err == nil {
			return &t
		}
	}
	return nil
}

func parseTimeP(s *string) *time.Time {
	if s == nil {
		return nil
	}
	return parseTime(*s)
}

// timeOrZero is limits.ts "time(x) ?? 0": the zero time stands for 0.
func timeOrZero(s string) time.Time {
	if t := parseTime(s); t != nil {
		return *t
	}
	return time.Time{}
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func toMeter(r Row, now time.Time) Meter {
	var used *float64
	if r.UsedPercent != nil {
		if v := *r.UsedPercent; finite(v) && v >= 0 && v <= 100 {
			used = &v
		}
	}
	resetsAt := parseTimeP(r.ResetsAt)
	observed := timeOrZero(r.ObservedAt)
	// Without a reset time, a window has certainly reset once a whole window
	// has passed since the reading: otherwise a full meter would block for
	// ever.
	length, known := windowLength[r.Source+"|"+r.Window]
	var lapsed bool
	if resetsAt != nil {
		lapsed = !resetsAt.After(now)
	} else {
		lapsed = known && !observed.IsZero() && !observed.Add(length).After(now)
	}
	// Only the tool's own word blocks: Claude reports a rounded 100 while
	// still answering, so the percentage never does.
	hit := r.Status == "full"
	if lapsed && r.Window == "week" && resetsAt != nil && !observed.IsZero() {
		weeks := int64(math.Ceil(float64(now.UnixMilli()-resetsAt.UnixMilli()+1) / float64(week.Milliseconds())))
		next := resetsAt.Add(time.Duration(max(1, weeks)) * week)
		passed, zero := *resetsAt, 0.0
		return Meter{Key: r.ID, Window: r.Window, Scope: r.Scope, Detail: r.Detail, Used: &zero, ResetsAt: &next, ObservedAt: observed, PassedAt: &passed}
	}
	return Meter{
		Key: r.ID, Window: r.Window, Scope: r.Scope, Detail: r.Detail,
		Used: used, ResetsAt: resetsAt, ObservedAt: observed,
		Lapsed: lapsed, Full: hit && !lapsed && !observed.IsZero(),
	}
}

// currentMeter: a reading that still says how much is used.
func currentMeter(m *Meter) bool {
	return m != nil && m.Used != nil && finite(*m.Used) && *m.Used >= 0 && *m.Used <= 100 && !m.Lapsed && !m.ObservedAt.IsZero()
}

// WeeklyMeter is the account's unscoped week while it has a usable reading
// (zero is valid); nil otherwise.
func WeeklyMeter(a Account) *Meter {
	if currentMeter(a.Week) {
		return a.Week
	}
	return nil
}

// ScopedWeekMeters are the account's model-scoped weeks (Claude's Fable
// week, owner direction 2026-11-28): each with a current reading, or lapsed.
func ScopedWeekMeters(a Account) []ScopedWeek {
	var out []ScopedWeek
	for i := range a.Scoped {
		m := &a.Scoped[i]
		if m.Window != "week" || m.Scope == "" || !(currentMeter(m) || m.Lapsed) {
			continue
		}
		s := ScopedWeek{Meter: *m}
		if currentMeter(m) {
			s.Current = m
		}
		out = append(out, s)
	}
	return out
}

// AvailablePercent is the share of a window still available, 0-100 (0 once
// it is full). A meter with no reading counts as 0.
func AvailablePercent(m Meter) float64 {
	if m.Full || m.Used == nil {
		return 0
	}
	return 100 - math.Min(100, math.Max(0, *m.Used))
}

// ResetClock is a countdown always to the minute, with no zero days, so a
// reset a few hours away reads as soon: "2d 6h 12m", "6h 29m", "29m" (owner
// direction 2026-10-11).
func ResetClock(d time.Duration) string {
	m := int64(math.Max(0, math.Ceil(float64(d)/float64(time.Minute))))
	days, hours := m/1440, (m%1440)/60
	var parts []string
	if days > 0 {
		parts = append(parts, strconv.FormatInt(days, 10)+"d")
	}
	if days > 0 || hours > 0 {
		parts = append(parts, strconv.FormatInt(hours, 10)+"h")
	}
	parts = append(parts, strconv.FormatInt(m%60, 10)+"m")
	return strings.Join(parts, " ")
}

// SortByAvailability orders a provider's accounts most usable first (owner
// direction 2026-10-11): those with quota left, most available first (a week
// whose reset has passed is full); then those with none left, soonest reset
// first; then those without a weekly reading. Equals keep their order.
func SortByAvailability(accounts []Account) []Account {
	type ranked struct {
		group int
		key   float64
	}
	rank := func(a Account) ranked {
		w := WeeklyMeter(a)
		if w == nil {
			return ranked{2, 0}
		}
		if left := AvailablePercent(*w); left > 0 {
			return ranked{0, -left}
		}
		if w.ResetsAt == nil {
			return ranked{1, math.MaxFloat64}
		}
		return ranked{1, float64(w.ResetsAt.UnixMilli())}
	}
	out := slices.Clone(accounts)
	slices.SortStableFunc(out, func(x, y Account) int {
		rx, ry := rank(x), rank(y)
		if rx.group != ry.group {
			return rx.group - ry.group
		}
		switch {
		case rx.key < ry.key:
			return -1
		case rx.key > ry.key:
			return 1
		}
		return 0
	})
	return out
}

// newest is the meter read last; the first of equals.
func newest(meters []Meter) *Meter {
	var best *Meter
	for i := range meters {
		if best == nil || meters[i].ObservedAt.After(best.ObservedAt) {
			best = &meters[i]
		}
	}
	return best
}

// planName: an internal tier code (default_raven) names no plan.
func planName(plan string) string {
	p := strings.TrimSpace(plan)
	if strings.HasPrefix(strings.ToLower(p), "default_") {
		return ""
	}
	return p
}

// newestRow is the row read last; the first of equals.
func newestRow(rows []Row) (Row, bool) {
	best, found := -1, false
	var at time.Time
	for i, r := range rows {
		if t := timeOrZero(r.ObservedAt); !found || t.After(at) {
			best, at, found = i, t, true
		}
	}
	if !found {
		return Row{}, false
	}
	return rows[best], true
}

func filterRows(rows []Row, keep func(Row) bool) []Row {
	var out []Row
	for _, r := range rows {
		if keep(r) {
			out = append(out, r)
		}
	}
	return out
}

// heldResets is the newest reading of each kind of reset, leaving out kinds
// with none left and ones that have expired. A reading that only says "one
// or more" (Claude Code's own record) gives way to an exact list (the Claude
// website's, which names each kind), whichever is newer: the list is what
// the provider's own page shows.
func heldResets(rows []Row, now time.Time) []Held {
	exact := slices.ContainsFunc(rows, func(r Row) bool {
		return r.Window == "resets" && r.Status != "some" && r.Status != "removed" && strings.TrimSpace(r.Scope) != ""
	})
	var kinds []string
	byKind := map[string]Row{}
	for _, r := range rows {
		if r.Window != "resets" || r.Scope == ReaderScope || (exact && r.Status == "some") {
			continue
		}
		kind := strings.TrimSpace(r.Scope)
		held, ok := byKind[kind]
		if !ok {
			kinds = append(kinds, kind)
		}
		if !ok || timeOrZero(r.ObservedAt).After(timeOrZero(held.ObservedAt)) {
			byKind[kind] = r
		}
	}
	var out []Held
	for _, kind := range kinds {
		r := byKind[kind]
		h := Held{
			Key: r.ID,
			// Codex names its resets in detail ("Full reset"); a snapshot
			// that sorts them by kind uses scope.
			Kind:       kind,
			AtLeast:    r.Status == "some",
			ExpiresAt:  parseTimeP(r.ResetsAt),
			ObservedAt: timeOrZero(r.ObservedAt),
		}
		if h.Kind == "" {
			h.Kind = strings.TrimSpace(r.Detail)
		}
		if r.Count != nil && *r.Count > 0 {
			h.Count = *r.Count
		}
		if h.Count > 0 && (h.ExpiresAt == nil || h.ExpiresAt.After(now)) {
			out = append(out, h)
		}
	}
	slices.SortStableFunc(out, func(a, b Held) int {
		switch {
		case a.ExpiresAt != nil && b.ExpiresAt == nil:
			return -1
		case a.ExpiresAt == nil && b.ExpiresAt != nil:
			return 1
		case a.ExpiresAt != nil && !a.ExpiresAt.Equal(*b.ExpiresAt):
			return a.ExpiresAt.Compare(*b.ExpiresAt)
		}
		return localeCompare(a.Kind, b.Kind)
	})
	return out
}

// resetReaders are the machines that read an account's resets from the
// Claude website: per machine its newest reader row, a machine that no
// longer reads it ("removed") left out, best first, then newest.
func resetReaders(rows []Row, now time.Time) []Reader {
	var machines []string
	byMachine := map[string]Row{}
	for _, r := range rows {
		if r.Window != "resets" || r.Scope != ReaderScope {
			continue
		}
		machine := strings.TrimSpace(r.Detail)
		held, ok := byMachine[machine]
		if !ok {
			machines = append(machines, machine)
		}
		if !ok || timeOrZero(r.ObservedAt).After(timeOrZero(held.ObservedAt)) {
			byMachine[machine] = r
		}
	}
	var out []Reader
	for _, machine := range machines {
		r := byMachine[machine]
		if r.Status == "removed" || r.Status == ReaderNotSignedIn {
			// Not read there (limits.ts: a window closed before the sign-in
			// was done says nothing).
			continue
		}
		at := timeOrZero(r.ObservedAt)
		status := r.Status
		if status == "" {
			status = ReaderOK
		}
		state := ReaderError
		if _, known := readerRank[status]; known && status != ReaderStale {
			state = status
		}
		if at.IsZero() || now.Sub(at) > ReaderStaleAfter {
			state = ReaderStale
		}
		if machine == "" {
			machine = "a machine"
		}
		out = append(out, Reader{Machine: machine, State: state, At: at})
	}
	slices.SortStableFunc(out, func(a, b Reader) int {
		if d := readerRank[a.State] - readerRank[b.State]; d != 0 {
			return d
		}
		return b.At.Compare(a.At)
	})
	return out
}

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

// apiCredit is the account's API credit (limits.ts apiCredit): what the
// Console says is left (scope "left") when it has said it, unless a
// collector's profile has been signed out of the Console since and no
// machine has said what is left for ReaderStaleAfter (another machine that
// reads the account may still be signed in there); else the newest other
// reading (the plan's monthly amount). None once it has expired (the next
// grant arrives with the next reading).
func apiCredit(rows []Row, now time.Time) *Credit {
	credits := filterRows(rows, func(r Row) bool { return r.Window == "credit" })
	monthly, hasMonthly := newestRow(filterRows(credits, func(r Row) bool { return r.Scope == "monthly" }))
	left, hasLeft := newestRow(filterRows(credits, func(r Row) bool { return r.Scope == "left" }))
	signedOutSince := hasMonthly && monthly.Status == "console-signed-out" &&
		(!hasLeft || timeOrZero(monthly.ObservedAt).Sub(timeOrZero(left.ObservedAt)) > ReaderStaleAfter)
	// The newest word on what is left is a machine's Console saying it is no
	// longer this account's (collector 0.4.59), and no machine's has read it
	// since.
	leftGone := hasLeft && left.Status == "console-signed-out"
	var shown *Credit
	if hasLeft && !signedOutSince && !leftGone {
		shown = creditOf(left, now)
	}
	if shown == nil {
		if r, ok := newestRow(filterRows(credits, func(r Row) bool { return r.Scope != "left" })); ok {
			shown = creditOf(r, now)
		}
	}
	if shown != nil && (leftGone || signedOutSince) {
		shown.ConsoleSignedOut = true
	}
	if shown != nil && !shown.Monthly && hasMonthly && monthly.Remaining != nil && finite(*monthly.Remaining) && *monthly.Remaining > 0 {
		shown.Plan = &CreditPlan{Amount: int64(math.Round(*monthly.Remaining))}
		if next := parseTimeP(monthly.ResetsAt); next != nil && next.After(now) {
			shown.Plan.NextGrantAt = next
		}
	}
	return shown
}

func creditOf(r Row, now time.Time) *Credit {
	if r.Remaining == nil || !finite(*r.Remaining) || *r.Remaining < 0 {
		return nil
	}
	expires := parseTimeP(r.ResetsAt)
	if expires != nil && !expires.After(now) {
		return nil
	}
	c := &Credit{Key: r.ID, Remaining: int64(math.Round(*r.Remaining)), Currency: "USD", ExpiresAt: expires, ObservedAt: timeOrZero(r.ObservedAt),
		Monthly: r.Scope == "monthly", ConsoleSignedOut: r.Scope == "monthly" && r.Status == "console-signed-out"}
	if r.Scope == "left" {
		c.Machine = strings.TrimSpace(r.Detail)
	}
	if r.Total != nil && finite(*r.Total) && *r.Total >= *r.Remaining {
		t := int64(math.Round(*r.Total))
		c.Total = &t
	}
	if currencyCode.MatchString(r.Currency) {
		c.Currency = r.Currency
	}
	return c
}

// ResetCount is how many unused resets an account holds, over every kind.
func ResetCount(a Account) int {
	n := 0
	for _, h := range a.Resets {
		n += h.Count
	}
	return n
}

var currencySymbol = map[string]string{"USD": "$", "GBP": "£", "EUR": "€"}

// Money is minor units as money, as the page's en-US format writes it:
// 19999 USD is $199.99, whole amounts drop the cents ($200), thousands are
// grouped ($1,250). A currency without a symbol here is "12.50 XYZ".
func Money(minor int64, currency string) string {
	neg := minor < 0
	if neg {
		minor = -minor
	}
	units := strconv.FormatInt(minor/100, 10)
	sym, ok := currencySymbol[currency]
	if ok {
		for i := len(units) - 3; i > 0; i -= 3 {
			units = units[:i] + "," + units[i:]
		}
	}
	amount := units
	if minor%100 != 0 {
		amount += "." + strconv.FormatInt(minor%100+100, 10)[1:]
	}
	sign := ""
	if neg {
		sign = "-"
	}
	if !ok {
		return sign + amount + " " + currency
	}
	return sign + sym + amount
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func toAccount(rows []Row, now time.Time) Account {
	head, _ := newestRow(rows)
	// The identity comes from organisation-aware rows when there are any:
	// an older collector's row attached to this account (attachLegacy) does
	// not decide it.
	aware := filterRows(rows, func(r Row) bool { return r.OrgKind != "" })
	idRow, ok := newestRow(aware)
	if !ok {
		idRow = head
	}
	email := strings.TrimSpace(firstNonEmpty(idRow.Label, head.Label))
	var metered []Meter
	for _, r := range rows {
		if !sideWindows[r.Window] && r.Status != "disabled" {
			metered = append(metered, toMeter(r, now))
		}
	}
	pick := func(window string) *Meter {
		var ms []Meter
		for _, m := range metered {
			if m.Window == window && m.Scope == "" {
				ms = append(ms, m)
			}
		}
		return newest(ms)
	}
	session, wk := pick("session"), pick("week")
	// The newest reading per scoped window: two machines (or an older
	// collector) may report the same one.
	var scopes []string
	byScope := map[string]Meter{}
	for _, m := range metered {
		if m.Scope == "" && (m.Window == "session" || m.Window == "week") {
			continue
		}
		key := m.Window + "|" + m.Scope
		held, ok := byScope[key]
		if !ok {
			scopes = append(scopes, key)
		}
		if !ok || m.ObservedAt.After(held.ObservedAt) {
			byScope[key] = m
		}
	}
	scoped := make([]Meter, 0, len(scopes))
	for _, k := range scopes {
		scoped = append(scoped, byScope[k])
	}
	slices.SortStableFunc(scoped, func(a, b Meter) int {
		return localeCompare(firstNonEmpty(a.Scope, a.Window), firstNonEmpty(b.Scope, b.Window))
	})

	a := Account{
		Key:      groupKey(idRow),
		Acct:     firstNonEmpty(idRow.Acct, head.Acct),
		Provider: head.Provider,
		Tool:     head.Source,
		Email:    email,
		OrgKind:  idRow.OrgKind,
		Identity: identityOf(idRow),
		Session:  session,
		Week:     wk,
		Scoped:   scoped,
		Resets:   heldResets(rows, now),
		Readers:  resetReaders(rows, now),
		Credit:   apiCredit(rows, now),
	}
	if t, ok := ToolLabel[head.Source]; ok {
		a.Tool = t
	}
	if r, ok := newestRow(filterRows(rows, func(r Row) bool { return r.Window == "extra" })); ok {
		a.Extra = &Extra{Enabled: r.Status != "disabled", Detail: strings.TrimSpace(r.Detail)}
	}
	// Windows can arrive in any order, including snapshots from before an
	// upgrade or downgrade.
	if r, ok := newestRow(filterRows(rows, func(r Row) bool { return planName(r.Plan) != "" })); ok {
		a.Plan = planName(r.Plan)
	}
	for _, r := range append(slices.Clone(aware), rows...) {
		if n := strings.TrimSpace(r.Name); n != "" {
			a.Org = n
			break
		}
	}
	for _, r := range aware {
		if r.Org != "" {
			a.OrgID = r.Org
			break
		}
	}
	a.Label = strings.Join(slices.DeleteFunc([]string{email, firstNonEmpty(a.Plan, a.Org)}, func(s string) bool { return s == "" }), " · ")
	for _, r := range rows {
		if t := timeOrZero(r.ObservedAt); t.After(a.ObservedAt) {
			a.ObservedAt = t
		}
	}
	if r, ok := newestRow(filterRows(rows, func(r Row) bool { return r.Payer != nil })); ok {
		p := *r.Payer
		a.Payer = &p
	}

	// A full scoped window blocks one model, not the account. Of two, the
	// one that comes back last blocks.
	for _, m := range []*Meter{session, wk} {
		if m != nil && m.Full && (a.BlockedBy == nil || laterReset(m, a.BlockedBy)) {
			a.BlockedBy = m
		}
	}
	switch {
	case a.BlockedBy != nil:
		a.State = StateBlocked
	case currentMeter(session) || currentMeter(wk):
		a.State = StateReady
	default:
		a.State = StateUnknown
	}
	return a
}

// laterReset: m comes back after last (no reset time is never).
func laterReset(m, last *Meter) bool {
	switch {
	case m.ResetsAt == nil:
		return last.ResetsAt != nil
	case last.ResetsAt == nil:
		return false
	}
	return m.ResetsAt.After(*last.ResetsAt)
}

// identityOf is the provider and email (else acct, else source): an account
// before organisations were reported.
func identityOf(r Row) string {
	if r.identityAcct && r.Acct != "" {
		return r.Provider + "|account:" + r.Acct
	}
	return r.Provider + "|" + firstNonEmpty(strings.ToLower(strings.TrimSpace(r.Label)), r.Acct, r.Source)
}

// namedKind: a Team or Enterprise organisation is named in an account's
// identity; a personal one is the person's own.
func namedKind(kind string) bool { return kind == "team" || kind == "enterprise" }

// groupKey: an account is a provider and email, and, once the collector
// reports it, the organisation's kind and a Team or Enterprise
// organisation's hash: a Team seat and the same person's personal plan are
// two accounts. Rows from before organisations were reported have no kind
// and still merge across machines by email.
func groupKey(r Row) string {
	if r.OrgKind == "" {
		return identityOf(r)
	}
	org := ""
	if namedKind(r.OrgKind) {
		org = firstNonEmpty(r.Org, strings.ToLower(strings.TrimSpace(r.Name)))
	}
	key := identityOf(r) + "|" + r.OrgKind
	if org != "" {
		key += "|" + org
	}
	return key
}

type awareGroup struct {
	key, kind           string
	rows                []Row
	accts, plans, names map[string]bool
}

// attachLegacy is where an older collector's row (no organisation) belongs
// while machines run mixed versions: the organisation-aware account of the
// same provider and acct (one login) whose plan it names, and for a Team or
// Enterprise organisation whose name it names too. It is left out when that
// account has a reading of the same window as new or newer, or when it is a
// bare plan row that adds nothing, or a row without a reading of its own
// (extra usage, a plan, no reset) that matches none of them. It returns the
// account key to add it to and true, "" and true to leave it out, or false:
// it matches no organisation and keeps a line of its own.
func attachLegacy(r Row, groups []awareGroup) (string, bool) {
	if r.Acct == "" {
		return "", false
	}
	var mine []awareGroup
	for _, g := range groups {
		if g.rows[0].Provider == r.Provider && g.accts[r.Acct] {
			mine = append(mine, g)
		}
	}
	if len(mine) == 0 {
		return "", false
	}
	// A reading taken outside the login (the Claude website's reset list and
	// the plan's API credit, for an account Claude Code is not signed in to
	// on that machine) names the organisation by its hash only: it joins the
	// login's account of that organisation (owner report 2026-12-05: the API
	// credit sat on a line of its own, apart from the same account's resets).
	if (r.Window == "resets" || r.Window == "credit") && r.Org != "" {
		for _, g := range mine {
			if slices.ContainsFunc(g.rows, func(x Row) bool { return x.Org == r.Org }) {
				return g.key, true
			}
		}
	}
	plan := strings.ToLower(planName(r.Plan))
	name := strings.ToLower(strings.TrimSpace(r.Name))
	if r.Window == "plan" && plan == "" && name == "" {
		return "", true
	}
	var match *awareGroup
	for i := range mine {
		g := &mine[i]
		named := name != "" && g.names[name]
		if (plan != "" && g.plans[plan] || plan == "" && named) && (!namedKind(g.kind) || named) {
			match = g
			break
		}
	}
	// A row with no reading of its own that matches none of the login's
	// organisations is an old collector's leftover: its id is never written
	// again, so it would stay for ever.
	if match == nil {
		if r.Window == "plan" || r.Window == "extra" || r.ResetsAt == nil || *r.ResetsAt == "" {
			return "", true
		}
		return "", false
	}
	at := timeOrZero(r.ObservedAt)
	if slices.ContainsFunc(match.rows, func(x Row) bool {
		return x.Window == r.Window && x.Scope == r.Scope && !timeOrZero(x.ObservedAt).Before(at)
	}) {
		return "", true
	}
	return match.key, true
}

func providerRank(p string) int {
	if i := slices.Index(ProviderOrder, p); i >= 0 {
		return i
	}
	return len(ProviderOrder)
}

// Build is the page's accounts from GET /api/limits rows (limits.ts
// buildAccounts, without the browser's own plan labels): one per provider,
// email and organisation, in provider order, then by email, so lines never
// reshuffle as states change. rows is not changed.
func Build(rows []Row, now time.Time) []Account {
	items := slices.Clone(rows)
	verified := map[string]bool{}
	for _, it := range items {
		if it.QuotaSource == "account-api" && it.Acct != "" {
			verified[it.Provider+"|"+it.Acct] = true
		}
	}
	for i, it := range items {
		if verified[it.Provider+"|"+it.Acct] {
			items[i].identityAcct = true
		}
	}
	// A collector cannot label a logged-out account from the current login:
	// its label comes from another row with the same provider and account
	// hash. Conflicting labels are ambiguous; never guess or merge by
	// matching quota.
	labels := map[string]map[string]string{}
	for _, it := range items {
		email := strings.TrimSpace(it.Label)
		if it.Acct == "" || email == "" {
			continue
		}
		key := it.Provider + "|" + it.Acct
		if labels[key] == nil {
			labels[key] = map[string]string{}
		}
		labels[key][strings.ToLower(email)] = email
	}
	for i, it := range items {
		if strings.TrimSpace(it.Label) != "" || it.Acct == "" {
			continue
		}
		if known := labels[it.Provider+"|"+it.Acct]; len(known) == 1 {
			for _, email := range known {
				items[i].Label = email
			}
		}
	}
	// Once an updated collector is present, legacy Codex meters cannot be
	// trusted: they may hold another login's quota from a resumed thread.
	// Their account identities stay; a newly attributed meter is required.
	if slices.ContainsFunc(items, func(it Row) bool { return it.Source == "codex" && it.QuotaSource != "" }) {
		for i, it := range items {
			if it.Source == "codex" && it.QuotaSource == "" && it.Window != "plan" {
				items[i].Window, items[i].Plan, items[i].UsedPercent, items[i].ResetsAt, items[i].Status = "plan", "", nil, nil, ""
			}
		}
	}
	var order []string
	groups := map[string][]Row{}
	add := func(key string, r Row) {
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], r)
	}
	for _, it := range items {
		if it.OrgKind != "" {
			add(groupKey(it), it)
		}
	}
	aware := make([]awareGroup, 0, len(order))
	for _, key := range order {
		rs := slices.Clone(groups[key])
		g := awareGroup{key: key, kind: rs[0].OrgKind, rows: rs, accts: map[string]bool{}, plans: map[string]bool{}, names: map[string]bool{}}
		for _, r := range rs {
			if r.Acct != "" {
				g.accts[r.Acct] = true
			}
			if p := strings.ToLower(planName(r.Plan)); p != "" {
				g.plans[p] = true
			}
			if n := strings.ToLower(strings.TrimSpace(r.Name)); n != "" {
				g.names[n] = true
			}
		}
		aware = append(aware, g)
	}
	type attach struct {
		key string
		row Row
	}
	var attached []attach
	for _, it := range items {
		if it.OrgKind != "" {
			continue
		}
		switch to, matched := attachLegacy(it, aware); {
		case !matched:
			add(groupKey(it), it)
		case to != "":
			attached = append(attached, attach{to, it})
		}
	}
	for _, a := range attached {
		add(a.key, a.row)
	}
	accounts := make([]Account, 0, len(order))
	for _, key := range order {
		accounts = append(accounts, toAccount(groups[key], now))
	}
	// An older collector's line beside the same email's organisation-aware
	// ones says which plan it is, or that its organisation is unknown, so no
	// two lines read the same.
	withOrgs := map[string]bool{}
	for _, a := range accounts {
		if a.OrgKind != "" && a.Email != "" {
			withOrgs[a.Provider+"|"+strings.ToLower(a.Email)] = true
		}
	}
	for i := range accounts {
		a := &accounts[i]
		if a.OrgKind != "" || a.Email == "" || !withOrgs[a.Provider+"|"+strings.ToLower(a.Email)] {
			continue
		}
		a.Label = a.Email + " · " + firstNonEmpty(a.Plan, a.Org, "organisation unknown")
		for j := range accounts {
			if j != i && accounts[j].Provider == a.Provider && accounts[j].Label == a.Label {
				a.Label += " · organisation unknown"
				break
			}
		}
	}
	slices.SortStableFunc(accounts, func(a, b Account) int {
		if d := providerRank(a.Provider) - providerRank(b.Provider); d != 0 {
			return d
		}
		for _, c := range [][2]string{{a.Email, b.Email}, {a.Tool, b.Tool}, {a.Label, b.Label}, {a.OrgKind, b.OrgKind}, {a.Key, b.Key}} {
			if d := localeCompare(c[0], c[1]); d != 0 {
				return d
			}
		}
		return 0
	})
	return accounts
}

// punctuationOrder is the order the browser's collation (ICU's root
// order) gives the ASCII marks, which all come before digits and letters.
const punctuationOrder = " _-,;:!?.'\"()[]{}@*/\\&#%`^+<=>|~$"

// collationClass places a character as the browser's collation does at its
// first level: marks, then digits, then letters regardless of case.
func collationClass(r rune) (int, rune) {
	switch {
	case unicode.IsLetter(r):
		return 2, unicode.ToLower(r)
	case unicode.IsDigit(r):
		return 1, r
	}
	if i := strings.IndexRune(punctuationOrder, r); i >= 0 {
		return 0, rune(i)
	}
	return 0, rune(len(punctuationOrder)) + r
}

// localeCompare stands in for the page's String.localeCompare: marks before
// digits before letters, case ignored, then lower case before upper case.
// It agrees with the browser on the names, emails and labels the page
// sorts; it is not a full collation.
func localeCompare(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	for i := 0; i < len(ra) && i < len(rb); i++ {
		ca, va := collationClass(ra[i])
		cb, vb := collationClass(rb[i])
		if ca != cb {
			return ca - cb
		}
		if va != vb {
			if va < vb {
				return -1
			}
			return 1
		}
	}
	if len(ra) != len(rb) {
		return len(ra) - len(rb)
	}
	for i := range ra {
		if ra[i] != rb[i] {
			if unicode.IsLower(ra[i]) {
				return -1
			}
			return 1
		}
	}
	return 0
}
