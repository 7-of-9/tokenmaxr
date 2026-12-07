package tray

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/7-of-9/tokenmaxr/collector/internal/buildinfo"
)

// LineKind is how the panel draws a line.
type LineKind int

const (
	// LineText is ink: the provider rows.
	LineText LineKind = iota
	// LineOK and LineError are the machine heading, with a green or red dot.
	LineOK
	LineError
	// LineDim is muted: the machine and fleet line.
	LineDim
	// LineRule is a thin divider (no text).
	LineRule
	// LineAction is a popup action row: clickable, highlighted under the
	// mouse or keyboard. LineActionOff is one that is greyed out (Syncing…),
	// LineArmed the Quit row waiting for its second click, in red.
	LineAction
	LineActionOff
	LineArmed
)

// PanelLine is one line of the pinned panel (or the click popup), laid out
// for a monospace font. Hi..HiEnd (runes) is a span drawn in the accent
// green: a provider row's "+67.5K", the tokens its latest event added.
// Age..AgeEnd is that row's age ("2 min ago"). Quiet means the event is
// more than an hour old, so those two spans are gray at a lighter weight
// instead, and the +value is not the accent green.
// Action is what clicking the line does in the popup (ActNone: nothing);
// Selected marks the row under the mouse or keyboard. Links are spans that
// act on their own click (Metrics.LinkAt), drawn as links: the account
// line's repository and Settings…. Header marks the branded header's lines
// (the heading, status and account lines: Metrics.Brand), which are taller
// and sit beside the icon.
type PanelLine struct {
	Text        string
	Kind        LineKind
	Hi, HiEnd   int
	Action      Action
	Selected    bool
	Quiet       bool
	Age, AgeEnd int
	Links       [2]Link
	Header      bool
	// Armed is the text of a row that confirms on a second click, while it
	// waits for it (Stop publishing: what stopping does to the fleet).
	Armed string
	// Row says what the line is, for a renderer that lays a row's cells out
	// itself at fixed positions (Windows, Styled); Text is always the whole
	// line for a monospace one. Cells are the row's cells (RowProvider: name,
	// age, +latest, 24 h, 30 d; RowAccount: account, state; RowHead: the
	// same columns' labels) and Key the provider's id (its colour).
	Row   RowKind
	Cells [5]string
	Key   string
	// Fold: the row opens and closes a section (its Text may end in the
	// mark; FoldLabel is the text without it). Tone colours a row's state.
	Fold Fold
	Tone Tone
	// Chips are a RowAccount row's payer, API credit and resets
	// (AccountSummary; ChipPayer, ...), empty when unknown: an array, so
	// lines stay comparable.
	Chips [MaxChips]Chip
	// Tall: a RowAccount row with room for its chips' Sub line under them
	// (every row of a list where one has one, so the rows stay even).
	Tall bool
	// Copy is what a click on a RowAccount row's name puts on the
	// clipboard: the account's whole email, however the row cuts it (owner
	// direction 2026-12-07: "make sure I can copy these email addresses
	// easily"). Copied: it was just copied ("copied" shows after it).
	Copy   string
	Copied bool
}

// RowKind is what a line is (PanelLine.Row).
type RowKind int

const (
	RowText RowKind = iota
	// RowStatus is the status line under the heading ("Up to date").
	RowStatus
	// RowProvider is a provider row, RowAccount a Claude account's row
	// under it (WebRows).
	RowProvider
	RowAccount
	// RowHead labels the provider columns (Styled adds it).
	RowHead
	// RowFoot is the build line at the bottom.
	RowFoot
)

// Fold is a section heading's disclosure state.
type Fold int

const (
	FoldNone Fold = iota
	FoldClosed
	FoldOpen
)

// Link is a clickable span of a line: runes From..To run Action.
type Link struct {
	From, To int
	Action   Action
}

// PanelState is what the renderer shows for the pinned panel.
type PanelState struct {
	Shown bool
	Lines []PanelLine
	// X, Y is where the panel was left (screen coordinates, the platform's
	// own); Placed is false until it has been moved once, for the default
	// spot.
	X, Y   int
	Placed bool
}

// ProviderCols are the panel's provider columns: name, age, +latest │ 24h
// total, 30d total.
var ProviderCols = []Col{
	{}, {Gap: "   "}, {Right: true, Gap: "   "},
	{Gap: "  "}, {Gap: "   "}, {Right: true, Gap: " "}, {Gap: "   "}, {Right: true, Gap: " "},
}

// cells are a provider row's cells for ProviderCols.
func (p ProviderLine) cells() []string {
	return []string{p.Name, p.Ago, p.Last, "│", "24h", p.Day, "30d", p.Month}
}

// ProviderRows are the provider lines in aligned columns:
// "Claude   2 min ago   +67.5K  │   24h 20.1B   30d 13.4B".
func ProviderRows(lines []ProviderLine) []string {
	rows := make([][]string, len(lines))
	for i, l := range lines {
		rows[i] = l.cells()
	}
	return Align(rows, ProviderCols)
}

// Panel shows the machine, current work and local provider totals.
func Panel(v View) []PanelLine { return panel(v, WebSection{}) }

// panel is Panel with the Claude accounts section (the popup and the main
// window; the pinned panel has none): the Claude row is its heading, and
// its rows follow it. With no Claude row, the section has a heading of its
// own after the providers.
func panel(v View, web WebSection) []PanelLine {
	fold := webFold(web)
	// Each row that opens accounts shows its mark after its name.
	provs := slices.Clone(v.Providers)
	for i := range provs {
		if provs[i].Provider == webProvider {
			provs[i].Name += webMark(fold)
		} else if f, _ := web.othersFold(provs[i].Provider); f != FoldNone {
			provs[i].Name += webMark(f)
		}
	}
	heading := PanelLine{Text: "● " + buildinfo.Product + " · " + v.Machine, Kind: LineOK, HiEnd: 1, Header: true}
	if v.Color != Green {
		heading.Kind = LineError
	}
	out := []PanelLine{heading}
	if status := strings.TrimPrefix(v.Status, "● "); status != "" {
		out = append(out, PanelLine{Text: status, Kind: LineDim, Header: true, Row: RowStatus})
	}
	if v.Account != "" {
		out = append(out, PanelLine{Text: v.Account, Kind: LineDim, Links: accountLinks(v), Header: true})
	}
	placed := fold == FoldNone
	if len(v.Providers) > 0 {
		out = append(out, PanelLine{Kind: LineRule})
		for i, row := range ProviderRows(provs) {
			p := v.Providers[i]
			l := PanelLine{Text: row, Quiet: !p.Fresh, Row: RowProvider, Key: p.Provider,
				Cells: [5]string{p.Name, p.Ago, p.Last, p.Day, p.Month}}
			// The age follows the name column (a name may hold the age's
			// digits, so the search starts after it).
			skip := utf8.RuneCountInString(provs[i].Name)
			if start := runeIndex(string([]rune(row)[skip:]), p.Ago); start >= 0 {
				l.Age, l.AgeEnd = skip+start, skip+start+utf8.RuneCountInString(p.Ago)
			}
			// The +value is the third column: after the name and age
			// columns, right aligned, so it ends where the "│" gap starts.
			if end := runeIndex(row, "  │"); end > 0 {
				n := utf8.RuneCountInString(p.Last)
				l.Hi, l.HiEnd = end-n, end
			}
			if !placed && p.Provider == webProvider {
				l.Action, l.Fold, placed = ActWebToggle, fold, true
				out = append(out, l)
				out = append(out, WebRows(web)...)
				continue
			}
			if f, act := web.othersFold(p.Provider); f != FoldNone && p.Provider != webProvider {
				l.Action, l.Fold = act, f
				out = append(out, l)
				out = append(out, OtherRows(web, p.Provider)...)
				continue
			}
			out = append(out, l)
		}
	}
	if !placed && len(web.Accounts) > 0 {
		out = append(out, PanelLine{Kind: LineRule},
			PanelLine{Text: WebHeading + webMark(fold), Kind: LineAction, Action: ActWebToggle, Fold: fold})
		out = append(out, WebRows(web)...)
	}
	// A provider the fleet has accounts of and this machine has no row
	// for: a heading of its own after the providers.
	for _, p := range web.Others {
		if len(p.Accounts) == 0 || slices.ContainsFunc(v.Providers, func(l ProviderLine) bool { return l.Provider == p.Provider }) {
			continue
		}
		f, act := web.othersFold(p.Provider)
		out = append(out, PanelLine{Text: p.Name + " accounts" + webMark(f), Kind: LineAction, Action: act, Fold: f})
		out = append(out, OtherRows(web, p.Provider)...)
	}
	return out
}

// webProvider is the provider whose row heads the accounts section.
const webProvider = "anthropic"

// accountLinks make the account line's names open what they name, one click
// from the UI (owner direction 2026-10-05): the repository after "→ " the
// GitHub dashboard, and "Settings…" (GitHub not signed in) the settings
// page. The API part is status, not a link.
func accountLinks(v View) [2]Link {
	var links [2]Link
	n := 0
	add := func(from, to int, act Action) {
		if act != ActNone && from >= 0 && to > from && n < len(links) {
			links[n] = Link{From: from, To: to, Action: act}
			n++
		}
	}
	text := v.Account
	end := utf8.RuneCountInString(text)
	api := runeIndex(text, " · API ")
	if i := runeIndex(text, "→ "); i >= 0 {
		to := end
		if api > i {
			to = api
		}
		if v.Dashboard != "" {
			add(i+2, to, ActDashboard)
		}
	} else if i := runeIndex(text, "Settings…"); i >= 0 {
		add(i, i+utf8.RuneCountInString("Settings…"), ActSettings)
	}
	return links
}

// runeIndex is the rune offset of sub in s, or -1.
func runeIndex(s, sub string) int {
	for i := range s {
		if len(s[i:]) >= len(sub) && s[i:i+len(sub)] == sub {
			return utf8.RuneCountInString(s[:i])
		}
	}
	return -1
}
