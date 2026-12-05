package tray

import (
	"fmt"
	"strings"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/dash"
)

// Each account's lines from the dashboard, under its row in the app's
// window (owner direction 2026-12-05: "Everything I see on the web, I want
// to see in the desktop app as well ... Amounts remaining, quotas, reset
// times"): what /tokens/agents shows on the account's line, as two rows of
// chips. The first says what it is and how much of its week is left (who
// pays, the plan, the share of the weekly quota still available, when the
// week resets); the second the rest (a session limit and when it lifts, the
// 5-hour window, a model's own week, unused limit resets, the plan's API
// credit, when it was read). A Claude login that is a Team seat and a
// personal plan has two lines, as on the page. The figures are the page's
// own (internal/dash ports its limits.ts), so the two never disagree.

// ChipTone is how a renderer colours a chip.
type ChipTone int

const (
	// ChipPlain is ink, ChipDim muted.
	ChipPlain ChipTone = iota
	ChipDim
	// ChipLevel is coloured by Severity, as the page's gauges are: green at
	// 0, amber at 0.5, red at 1.
	ChipLevel
	// ChipTag is the payer's code, drawn as a tag; ChipTagOff a retired
	// payer's or "???" (no payer named yet).
	ChipTag
	ChipTagOff
	// ChipGood is a held reset or credit (green), ChipWarn one that expires
	// within two days (amber), ChipBad used up (red).
	ChipGood
	ChipWarn
	ChipBad
)

// Chip is one piece of an account's line.
type Chip struct {
	Text string
	Tone ChipTone
	// Severity is ChipLevel's badness, 0..1.
	Severity float64
}

// MaxChips is the most chips a row shows; a line never has more.
const MaxChips = 12

// AccountLine is one dashboard line of an account: Top and Rest are its two
// rows of chips.
type AccountLine struct {
	Top, Rest []Chip
}

// soonResets is how close a reset's or credit's expiry is when it turns
// amber (the page's is-soon).
const soonResets = 48 * time.Hour

// LineOf is account a's line as the app shows it at now, its times in loc.
func LineOf(a dash.Account, now time.Time, loc *time.Location) AccountLine {
	if loc == nil {
		loc = time.Local
	}
	var top, rest []Chip
	if p := a.Payer; p != nil && p.Code != "" {
		tone := ChipTag
		if p.Retired || p.Unknown {
			tone = ChipTagOff
		}
		top = append(top, Chip{Text: p.Code, Tone: tone})
	}
	plan := a.Plan
	if plan == "" {
		plan = "Plan unavailable"
	}
	top = append(top, Chip{Text: plan, Tone: ChipPlain})
	// A Team or Enterprise organisation's name, or any organisation's when
	// there is no plan (the page's OrgName).
	if a.Org != "" && (a.OrgKind == "team" || a.OrgKind == "enterprise" || a.Plan == "") {
		top = append(top, Chip{Text: a.Org, Tone: ChipDim})
	}
	if week := dash.WeeklyMeter(a); week != nil {
		left := dash.AvailablePercent(*week)
		text := fmt.Sprintf("%d%% left this week", int(left+0.5))
		if left <= 0 {
			text = "week used up"
		}
		top = append(top, Chip{Text: text, Tone: ChipLevel, Severity: 1 - left/100})
		if week.ResetsAt != nil {
			at := *week.ResetsAt
			sev := clamp01(float64(at.Sub(now)) / float64(7*24*time.Hour))
			top = append(top, Chip{Text: "resets in " + dash.ResetClock(at.Sub(now)) + " · " + soonDate(at, now, loc), Tone: ChipLevel, Severity: sev})
		} else {
			top = append(top, Chip{Text: "reset time unavailable", Tone: ChipDim})
		}
	} else if a.Week != nil && a.Week.Lapsed {
		top = append(top, Chip{Text: "reset passed · awaiting a new reading", Tone: ChipDim})
	} else {
		top = append(top, Chip{Text: "no weekly reading", Tone: ChipDim})
	}

	if b := a.BlockedBy; b != nil && b.Window == "session" {
		text := "limited"
		if b.ResetsAt != nil && b.ResetsAt.After(now) {
			text += " · back in " + dash.ResetClock(b.ResetsAt.Sub(now))
		}
		rest = append(rest, Chip{Text: text, Tone: ChipBad})
	}
	if week := a.Week; week != nil && week.PassedAt != nil {
		rest = append(rest, Chip{Text: "reset " + resetDate(*week.PassedAt, loc) + " · full", Tone: ChipGood})
	}
	if s := a.Session; s != nil && current(*s) {
		left := dash.AvailablePercent(*s)
		rest = append(rest, Chip{Text: fmt.Sprintf("5h %d%% left", int(left+0.5)), Tone: ChipLevel, Severity: 1 - left/100})
	}
	for _, sc := range dash.ScopedWeekMeters(a) {
		left := 100.0
		if sc.Current != nil {
			left = dash.AvailablePercent(*sc.Current)
		}
		text := fmt.Sprintf("%s %d%% left", sc.Meter.Scope, int(left+0.5))
		if left <= 0 {
			text = sc.Meter.Scope + " used up"
		}
		if r := sc.Meter.ResetsAt; sc.Current != nil && r != nil && a.Week != nil && a.Week.ResetsAt != nil && absDur(r.Sub(*a.Week.ResetsAt)) > time.Hour {
			text += " · resets " + resetDate(*r, loc)
		}
		rest = append(rest, Chip{Text: text, Tone: ChipLevel, Severity: 1 - left/100})
	}
	if w := a.Week; w != nil && strings.TrimSpace(w.Detail) != "" && dash.WeeklyMeter(a) != nil {
		rest = append(rest, Chip{Text: strings.TrimSpace(w.Detail), Tone: ChipDim})
	}
	rest = append(rest, resetsChips(a, now, loc)...)
	if c := a.Credit; c != nil {
		tone := ChipGood
		if c.Remaining == 0 {
			tone = ChipBad
		} else if c.ExpiresAt != nil && c.ExpiresAt.Sub(now) < soonResets {
			tone = ChipWarn
		}
		text := "API " + dash.Money(c.Remaining, c.Currency)
		if c.Total != nil {
			text += " of " + dash.Money(*c.Total, c.Currency)
		}
		text += " left"
		if c.ExpiresAt != nil {
			text += " · expires " + dayMonth(*c.ExpiresAt, loc)
		}
		rest = append(rest, Chip{Text: text, Tone: tone})
	}
	observed := a.ObservedAt
	if w := dash.WeeklyMeter(a); w != nil {
		observed = w.ObservedAt
	}
	if !observed.IsZero() {
		tone := ChipDim
		if now.Sub(observed) >= 24*time.Hour {
			tone = ChipWarn
		}
		rest = append(rest, Chip{Text: "read " + agoText(observed, now, loc), Tone: tone})
	}
	return AccountLine{Top: top, Rest: rest}
}

// resetsChips are the unused limit resets an account holds, each kind by
// name when the source names them ("2 Fable · 1 Weekly resets"), with the
// first use-by date; "no resets" for a Claude account read from claude.ai
// that holds none (the page's ResetsTag and NoResets).
func resetsChips(a dash.Account, now time.Time, loc *time.Location) []Chip {
	count := dash.ResetCount(a)
	if count == 0 {
		for _, r := range a.Readers {
			if a.Provider == "anthropic" && r.State == "ok" {
				return []Chip{{Text: "no resets", Tone: ChipDim}}
			}
		}
		return nil
	}
	atLeast, named := false, true
	var kinds []string
	for _, h := range a.Resets {
		atLeast = atLeast || h.AtLeast
		name := strings.TrimSpace(h.Kind)
		for _, suffix := range []string{" resets", " reset", "resets", "reset"} {
			if len(name) > len(suffix) && strings.EqualFold(name[len(name)-len(suffix):], suffix) {
				name = strings.TrimSpace(name[:len(name)-len(suffix)])
				break
			}
		}
		if h.AtLeast || name == "" {
			named = false
		}
		kinds = append(kinds, fmt.Sprintf("%d %s", h.Count, name))
	}
	var text string
	switch {
	case named:
		text = strings.Join(kinds, " · ")
		if len(kinds) == 1 {
			text += plural(count, " reset", " resets")
		}
	case atLeast:
		text = fmt.Sprintf("%d+ resets", count)
	default:
		text = fmt.Sprintf("%d%s", count, plural(count, " reset", " resets"))
	}
	tone := ChipGood
	if first := a.Resets[0].ExpiresAt; first != nil {
		text += " · use by " + dayMonth(*first, loc)
		if first.Sub(now) < soonResets {
			tone = ChipWarn
		}
	}
	return []Chip{{Text: text, Tone: tone}}
}

// current is the page's currentMeter: a reading that still says how much
// is used.
func current(m dash.Meter) bool {
	return m.Used != nil && *m.Used >= 0 && *m.Used <= 100 && !m.Lapsed && !m.ObservedAt.IsZero()
}

// ChipText is chips as one line of text (a monospace renderer's); empty
// chips are left out.
func ChipText(chips []Chip) string {
	parts := make([]string, 0, len(chips))
	for _, c := range chips {
		if c.Text == "" {
			continue
		}
		if c.Tone == ChipTag || c.Tone == ChipTagOff {
			parts = append(parts, "["+c.Text+"]")
			continue
		}
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, " · ")
}

// resetDate is the page's RESET_DATE: "Tue 9 Dec, 09:00".
func resetDate(t time.Time, loc *time.Location) string {
	t = t.In(loc).Round(time.Minute)
	return t.Format("Mon 2 Jan, 15:04")
}

// soonDate is a reset in the coming six days by its weekday and time ("Sat
// 18:00"), as the page's clock() names one, else resetDate: short enough
// for the window's width beside its countdown.
func soonDate(t, now time.Time, loc *time.Location) string {
	if d := t.Sub(now); d > 0 && d < 6*24*time.Hour {
		return t.In(loc).Round(time.Minute).Format("Mon 15:04")
	}
	return resetDate(t, loc)
}

// dayMonth is "9 Dec".
func dayMonth(t time.Time, loc *time.Location) string { return t.In(loc).Format("2 Jan") }

// agoText is the page's ago(): "just now", "4 min ago", "3 h ago", "12 Sep".
func agoText(t, now time.Time, loc *time.Location) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()+0.5))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()+0.5))
	}
	return dayMonth(t, loc)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func clamp01(v float64) float64 { return min(1, max(0, v)) }

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
