package tray

import (
	"fmt"
	"strings"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/dash"
)

// What an account's row shows beside its name, from the dashboard's lines
// (owner direction 2026-12-05: "just show me the dollar figures for the API
// and the number of ... bonus resets that are available ... I want it all on
// one line"): who pays, as a tag before the name, then two cells, each about
// one sign-in (owner direction 2026-12-07: "There are two distinct places
// that need to be signed in ... Claude web and Claude Console"). The API
// cell is the Console's: the plan's API credit left, or "sign in console";
// a click on it opens the Console. The resets cell is claude.ai's: the
// Fable resets held as a purple reset icon and a count, and the rest (the
// weekly limit's) as a green one, no words, said on hover, or "sign in web";
// a click on it opens claude.ai's usage page. The figures are the page's own
// (internal/dash ports its limits.ts), so the two never disagree.

// ChipTone is how a renderer colours a chip.
type ChipTone int

const (
	// ChipPlain is ink, ChipDim muted.
	ChipPlain ChipTone = iota
	ChipDim
	// ChipTag is the payer's code, drawn as a tag; ChipTagOff a retired
	// payer's or "???" (no payer named yet).
	ChipTag
	ChipTagOff
	// ChipGood is a held reset or credit (green), ChipWarn one that expires
	// within two days (amber), ChipBad spent (red).
	ChipGood
	ChipWarn
	ChipBad
	// ChipPurple is held Fable resets: the purple of the page's Fable
	// battery.
	ChipPurple
	// ChipAsk is a sign-in the cell waits for ("sign in console", "sign in
	// web"): amber, with a " ›".
	ChipAsk
)

// ChipIcon is what a renderer draws before a chip's text.
type ChipIcon int

const (
	IconNone ChipIcon = iota
	// IconReset is a held reset's circular arrow, the page's.
	IconReset
)

// Chip is one piece of an account's row.
type Chip struct {
	Text string
	Tone ChipTone
	Icon ChipIcon
	// Tip says what the chip is, on hover ("" none).
	Tip string
	// Action is what a click on the chip does (ActNone: its row's).
	Action Action
	// Sub is said under the chip in small type: the machines whose Chrome
	// is signed in where the cell's figure comes from (owner direction
	// 2026-12-07: "The machine name just underneath them in small type").
	Sub string
}

// AccountSummary is an account's payer, API credit and resets; an empty
// chip says nothing is known. Other: the page does not track it (its Other
// list), and it is listed under the tracked ones.
type AccountSummary struct {
	Payer, API Chip
	// Fable and Weekly are the resets held: Fable's, and every other kind's
	// (the weekly limit's, and the rare full or 5-hour one) together.
	Fable, Weekly Chip
	Other         bool
	// Recent is the newest reading of its quota (session, week or a model's
	// week). A collector reads only the account its tool is signed in to on
	// that machine, about every ten minutes, so InUse (read within
	// inUseWithin) is an account signed in somewhere now. Within the tracked
	// and the Other lists, those in use come first, then the rest, most
	// recently read first (owner direction 2026-12-05: "sort them by most
	// recently used ... within each provider").
	Recent time.Time
	InUse  bool
	// ConsoleSignIn: what is left of its API credit is not known because no
	// machine is signed in to the Claude Console for it
	// (dash.Credit.ConsoleSignedOut); its API cell asks for that sign-in.
	ConsoleSignIn bool
	// APIOn is the machine whose Chrome read what is left of the credit
	// from the Console (dash.Credit.Machine).
	APIOn string
}

// inUseWithin is how recent a quota reading makes an account in use.
const inUseWithin = 2 * time.Hour

// The summary's places in a row's Chips.
const (
	ChipPayer = iota
	ChipAPI
	ChipFable
	ChipWeekly
	// MaxChips is how many a row has.
	MaxChips
)

// soonResets is how close a reset's or credit's expiry is when it turns
// amber (the page's is-soon).
const soonResets = 48 * time.Hour

// The two sign-ins a row can ask for, in its cells.
const (
	SignInConsole = "sign in console"
	SignInWeb     = "sign in web"
)

// resetMeans is what a reset of each kind claude.ai names refills.
var resetMeans = map[string]string{
	"Fable":  "the Fable weekly limit",
	"Weekly": "the overall weekly limit",
	"Full":   "the weekly and 5-hour limits",
	"5-hour": "the 5-hour limit",
}

// resetPart is n held resets of a kind in a chip's note: "2 Fable resets:
// each refills the Fable weekly limit".
func resetPart(n int, kind string) string {
	kind = strings.TrimSpace(kind)
	name := kind
	switch {
	case name == "" || name == "Limit":
		name = "limit"
	case name != "Fable":
		name = strings.ToLower(name)
	}
	part := fmt.Sprintf("%d %s reset%s", n, name, plural(n))
	if means := resetMeans[kind]; means != "" {
		who := "each"
		if n == 1 {
			who = "it"
		}
		part += ": " + who + " refills " + means
	}
	return part
}

// tipDay is a date in a tip: "9 Mar".
func tipDay(t time.Time) string { return t.Local().Format("2 Jan") }

// SummaryOf is the summary of an account's lines on the dashboard (a
// Claude login that is a Team seat and a personal plan has two) at now: the
// first payer named, the first API credit, and the resets of all its lines
// together, Fable's and the rest; both counts, 0 among them, for a Claude
// account read from claude.ai (the page's NoResets).
func SummaryOf(lines []dash.Account, now time.Time) AccountSummary {
	var s AccountSummary
	type kind struct {
		count   int
		atLeast bool
		first   *time.Time
		parts   []string
	}
	var fable, weekly kind
	read := false
	for _, a := range lines {
		if p := a.Payer; p != nil && p.Code != "" && s.Payer.Text == "" {
			s.Payer = Chip{Text: p.Code, Tone: ChipTag}
			if p.Retired || p.Unknown {
				s.Payer.Tone = ChipTagOff
			}
		}
		if c := a.Credit; c != nil && s.API.Text == "" {
			s.API, s.ConsoleSignIn = creditChip(*c, now), c.ConsoleSignedOut
			if !c.Monthly && !c.ConsoleSignedOut {
				s.APIOn = c.Machine
			}
		}
		for _, m := range append([]dash.Meter{deref(a.Session), deref(a.Week)}, a.Scoped...) {
			if m.ObservedAt.After(s.Recent) {
				s.Recent = m.ObservedAt
			}
		}
		for _, h := range a.Resets {
			k := &weekly
			if strings.EqualFold(strings.TrimSpace(h.Kind), "Fable") {
				k = &fable
			}
			k.count += h.Count
			k.atLeast = k.atLeast || h.AtLeast
			if h.ExpiresAt != nil && (k.first == nil || h.ExpiresAt.Before(*k.first)) {
				t := *h.ExpiresAt
				k.first = &t
			}
			switch {
			case h.AtLeast:
				k.parts = append(k.parts, "Claude Code reports an unused reset, not how many or of which kind")
			case h.Count > 0:
				k.parts = append(k.parts, resetPart(h.Count, h.Kind))
			}
		}
		for _, r := range a.Readers {
			read = read || a.Provider == "anthropic" && r.State == dash.ReaderOK
		}
	}
	s.InUse = !s.Recent.IsZero() && now.Sub(s.Recent) < inUseWithin
	if fable.count == 0 && weekly.count == 0 && !fable.atLeast && !weekly.atLeast && !read {
		return s
	}
	chip := func(k kind, tone ChipTone, none string) Chip {
		c := Chip{Text: fmt.Sprint(k.count), Tone: tone, Icon: IconReset}
		switch {
		case k.atLeast:
			c.Text = fmt.Sprintf("%d+", max(k.count, 1))
		case k.count == 0:
			c.Tone, c.Tip = ChipDim, none
			return c
		}
		if k.first != nil && k.first.Sub(now) < soonResets {
			c.Tone = ChipWarn
		}
		c.Tip = strings.Join(k.parts, " · ")
		switch {
		case k.first != nil && k.count > 1:
			c.Tip += " · the first to use by " + tipDay(*k.first)
		case k.first != nil:
			c.Tip += " · use by " + tipDay(*k.first)
		}
		return c
	}
	s.Fable = chip(fable, ChipPurple, "No Fable resets held (a Fable reset refills the Fable weekly limit)")
	s.Weekly = chip(weekly, ChipGood, "No weekly resets held (a weekly reset refills the overall weekly limit)")
	return s
}

// creditChip is the API cell for a plan's credit: what the Console says is
// left (owner direction 2026-12-06: "I want to know how much is left"),
// the month's amount while that is not known, or "sign in console" when no
// machine is signed in to the Console for it.
func creditChip(c dash.Credit, now time.Time) Chip {
	amount := dash.Money(c.Remaining, c.Currency)
	if c.ConsoleSignedOut {
		tip := "What is left of the plan's " + amount + " a month of API credit is only on the Claude Console (platform.claude.com), which no machine is signed in to for this account. Click to sign in there; one sign-in on any machine counts."
		return Chip{Text: SignInConsole, Tone: ChipAsk, Tip: tip}
	}
	ch := Chip{Text: "API " + amount, Tone: ChipGood}
	var tip []string
	if c.Monthly {
		ch.Text += "/mo"
		tip = append(tip, "API credit: "+amount+" a month from the plan")
		if c.ExpiresAt != nil {
			tip = append(tip, "next granted "+tipDay(*c.ExpiresAt))
		}
	} else {
		ch.Text += " left"
		of := ""
		if c.Total != nil {
			of = " of " + dash.Money(*c.Total, c.Currency)
		}
		tip = append(tip, "API credit: "+amount+of+" left")
		if c.ExpiresAt != nil {
			tip = append(tip, "expires "+tipDay(*c.ExpiresAt))
		}
		if p := c.Plan; p != nil {
			grant := dash.Money(p.Amount, c.Currency) + " a month from the plan"
			if p.NextGrantAt != nil {
				grant += ", next granted " + tipDay(*p.NextGrantAt)
			}
			tip = append(tip, grant)
		}
		if !c.ObservedAt.IsZero() {
			tip = append(tip, "read "+c.ObservedAt.Local().Format("2 Jan 15:04"))
		}
	}
	ch.Tip = strings.Join(tip, " · ")
	switch {
	case c.Remaining == 0:
		ch.Tone = ChipBad
	case !c.Monthly && c.ExpiresAt != nil && c.ExpiresAt.Sub(now) < soonResets:
		// A monthly amount near its next grant is not running out.
		ch.Tone = ChipWarn
	}
	return ch
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// chips are a summary in a row's Chips.
func (s AccountSummary) chips() [MaxChips]Chip {
	var c [MaxChips]Chip
	c[ChipPayer], c[ChipAPI], c[ChipFable], c[ChipWeekly] = s.Payer, s.API, s.Fable, s.Weekly
	return c
}

// resets is the resets cell as text (a monospace renderer's, and app.dump):
// "Fable 2 · weekly 1", or the sign-in it waits for.
func (s AccountSummary) resets() string {
	switch {
	case s.Fable.Text != "" && s.Weekly.Text != "":
		return "Fable " + s.Fable.Text + " · weekly " + s.Weekly.Text
	case s.Weekly.Icon == IconReset:
		return "weekly " + s.Weekly.Text
	}
	return s.Weekly.Text
}

// figures are a summary's API credit and resets as text: "API $84.12 left ·
// Fable 2 · weekly 1".
func (s AccountSummary) figures() string {
	switch r := s.resets(); {
	case s.API.Text != "" && r != "":
		return s.API.Text + " · " + r
	case s.API.Text != "":
		return s.API.Text
	default:
		return r
	}
}

// tagged is a name with the payer's tag before it, as text: "[ACME]
// one@example.com".
func (s AccountSummary) tagged(name string) string {
	if s.Payer.Text == "" {
		return name
	}
	return "[" + s.Payer.Text + "] " + name
}

func deref(m *dash.Meter) dash.Meter {
	if m == nil {
		return dash.Meter{}
	}
	return *m
}
