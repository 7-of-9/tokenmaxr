package tray

import (
	"fmt"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/dash"
)

// What an account's row shows beside its name, from the dashboard's lines
// (owner direction 2026-12-05: "just show me the dollar figures for the API
// and the number of ... bonus resets that are available ... and whether I'm
// signed in or signed out. I want it all on one line"): who pays, as a tag
// before the name, the plan's API credit left and the unused limit resets
// it holds, in two columns left of its sign-in state. The figures are the
// page's own (internal/dash ports its limits.ts), so the two never
// disagree.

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
)

// Chip is one piece of an account's row.
type Chip struct {
	Text string
	Tone ChipTone
}

// AccountSummary is an account's payer, API credit and resets; an empty
// chip says nothing is known. Other: the page does not track it (its Other
// list), and it is listed under the tracked ones.
type AccountSummary struct {
	Payer, API, Resets Chip
	Other              bool
	// Recent is the newest reading of its quota (session, week or a model's
	// week). A collector reads only the account its tool is signed in to on
	// that machine, about every ten minutes, so InUse (read within
	// inUseWithin) is an account signed in somewhere now. Within the tracked
	// and the Other lists, those in use come first, then the rest, most
	// recently read first (owner direction 2026-12-05: "sort them by most
	// recently used ... within each provider").
	Recent time.Time
	InUse  bool
	// ConsoleSignIn: what is left of its API credit is not known because the
	// profile that reads it is not signed in to the Claude Console
	// (dash.Credit.ConsoleSignedOut); its row asks for that sign-in.
	ConsoleSignIn bool
}

// inUseWithin is how recent a quota reading makes an account in use.
const inUseWithin = 2 * time.Hour

// The summary's places in a row's Chips.
const (
	ChipPayer = iota
	ChipAPI
	ChipResets
	// MaxChips is how many a row has.
	MaxChips
)

// soonResets is how close a reset's or credit's expiry is when it turns
// amber (the page's is-soon).
const soonResets = 48 * time.Hour

// SummaryOf is the summary of an account's lines on the dashboard (a
// Claude login that is a Team seat and a personal plan has two) at now: the
// first payer named, the first API credit, and the resets of all its lines
// together; "no resets" for a Claude account read from claude.ai that holds
// none (the page's NoResets).
func SummaryOf(lines []dash.Account, now time.Time) AccountSummary {
	var s AccountSummary
	count, atLeast, read := 0, false, false
	var first *time.Time
	for _, a := range lines {
		if p := a.Payer; p != nil && p.Code != "" && s.Payer.Text == "" {
			s.Payer = Chip{Text: p.Code, Tone: ChipTag}
			if p.Retired || p.Unknown {
				s.Payer.Tone = ChipTagOff
			}
		}
		if c := a.Credit; c != nil && s.API.Text == "" {
			s.API = Chip{Text: "API " + dash.Money(c.Remaining, c.Currency), Tone: ChipGood}
			s.ConsoleSignIn = c.ConsoleSignedOut
			if c.Monthly {
				s.API.Text += "/mo"
			} else {
				// What the Console says is left (owner direction 2026-12-06:
				// "I want to know how much is left"), as the web page says it.
				s.API.Text += " left"
			}
			switch {
			case c.Remaining == 0:
				s.API.Tone = ChipBad
			case !c.Monthly && c.ExpiresAt != nil && c.ExpiresAt.Sub(now) < soonResets:
				// A monthly amount near its next grant is not running out.
				s.API.Tone = ChipWarn
			}
		}
		for _, m := range append([]dash.Meter{deref(a.Session), deref(a.Week)}, a.Scoped...) {
			if m.ObservedAt.After(s.Recent) {
				s.Recent = m.ObservedAt
			}
		}
		count += dash.ResetCount(a)
		for _, h := range a.Resets {
			atLeast = atLeast || h.AtLeast
			if h.ExpiresAt != nil && (first == nil || h.ExpiresAt.Before(*first)) {
				t := *h.ExpiresAt
				first = &t
			}
		}
		for _, r := range a.Readers {
			read = read || a.Provider == "anthropic" && r.State == dash.ReaderOK
		}
	}
	s.InUse = !s.Recent.IsZero() && now.Sub(s.Recent) < inUseWithin
	switch {
	case atLeast:
		s.Resets = Chip{Text: fmt.Sprintf("%d+ resets", max(count, 1)), Tone: ChipGood}
	case count == 1:
		s.Resets = Chip{Text: "1 reset", Tone: ChipGood}
	case count > 1:
		s.Resets = Chip{Text: fmt.Sprintf("%d resets", count), Tone: ChipGood}
	case read:
		s.Resets = Chip{Text: "no resets", Tone: ChipDim}
	}
	if (count > 0 || atLeast) && first != nil && first.Sub(now) < soonResets {
		s.Resets.Tone = ChipWarn
	}
	return s
}

// chips are a summary in a row's Chips.
func (s AccountSummary) chips() [MaxChips]Chip {
	var c [MaxChips]Chip
	c[ChipPayer], c[ChipAPI], c[ChipResets] = s.Payer, s.API, s.Resets
	return c
}

// figures are a summary's API credit and resets as text (a monospace
// renderer's): "API $84.12 · 2 resets".
func (s AccountSummary) figures() string {
	switch {
	case s.API.Text != "" && s.Resets.Text != "":
		return s.API.Text + " · " + s.Resets.Text
	case s.API.Text != "":
		return s.API.Text
	}
	return s.Resets.Text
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
