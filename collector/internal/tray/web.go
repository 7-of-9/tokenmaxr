package tray

import (
	"slices"
	"strings"
)

// The Claude accounts section (owner direction 2026-12-04: "an expansion
// under Claude line to show me all Claude accounts in the fleet, and their
// respective web-signin-status, across the entire fleet"): under the Claude
// provider row, one row per Claude account of the fleet saying where its
// sign-in to the Claude website stands, which is what reads its unused
// limit resets: signed in on this machine or another, or not read by any,
// and then the row opens the sign-in window here. A row signed in here opens
// that account's own browser window on claude.ai's usage page (owner
// direction 2026-12-05: "click that signed in here and have the profile pop
// up ... directly to the settings page so I can eyeball myself"). The Claude
// row opens and closes the section.

// WebState is where an account's website sign-in stands.
type WebState int

const (
	// WebNeeded: no machine of the fleet reads the account.
	WebNeeded WebState = iota
	// WebSignedIn: the machines in Where read it.
	WebSignedIn
	// WebSignedOut: it was read on the machines in Where and their sign-in
	// has lapsed.
	WebSignedOut
	// WebOpening: a sign-in window for it is open on the machines in Where
	// (this one when Where is empty).
	WebOpening
	// WebReading: a sign-in window for it was closed on the machines in
	// Where, which are about to read it.
	WebReading
	// WebTrouble: a sign-in for it on the machines in Where has not read
	// it, for the reason in Why ("blocked by claude.ai", ...).
	WebTrouble
)

// WebHere names this machine among the machines of an account's Where.
const WebHere = "here"

// WebAccount is one Claude account of the fleet.
type WebAccount struct {
	// Name is the account's email, or a short id when no machine knows it.
	Name  string
	State WebState
	// Where are the machines State is about, this one as WebHere and first.
	Where []string
	// Why is WebTrouble's reason, in a few words.
	Why string
	// Summary is what its row shows beside its name (SummaryOf): empty
	// until the app has read the dashboard's lines.
	Summary AccountSummary
}

// OtherAccount is an account of another provider (Codex, Grok, ...): its
// name and its dashboard lines.
type OtherAccount struct {
	Name    string
	Summary AccountSummary
}

// ProviderAccounts are a provider's accounts other than Claude's, under its
// row while the section is open.
type ProviderAccounts struct {
	// Provider is the provider's id ("openai"), as ProviderLine.Provider;
	// Name its tool's name ("Codex"), the heading of its accounts when this
	// machine has no row for it.
	Provider string
	Name     string
	Accounts []OtherAccount
}

// WebSection is the section as the app knows it.
type WebSection struct {
	// Open: the rows show (the app's state; open until closed).
	Open     bool
	Accounts []WebAccount
	// Error is the last sign-in window that did not open ("" when none).
	Error string
	// Others are the other providers' accounts with their dashboard lines;
	// OthersOpen the providers whose rows are open (each opens and closes
	// on its own, closed until clicked, so the window keeps to the screen).
	Others     []ProviderAccounts
	OthersOpen map[string]bool
}

// The section's texts.
const (
	WebHeading = "Claude accounts"
	// webSignIn is what every row that waits for a sign-in says, whichever
	// it waits for (claude.ai's, or the Console's for what is left of its API
	// credit) and wherever it is read: the row opens the window for it on
	// this machine (owner direction 2026-12-07: "Just \"Sign in\"").
	webSignIn   = "sign in"
	webNameMax  = 30
	webWhereMax = 26
	// webCellMax is a name as a cell: a renderer that lays cells out cuts it
	// to the room there is.
	webCellMax = 64
)

// CanSignIn reports whether the account's row opens the sign-in window
// here: every state but read somewhere already.
func (a WebAccount) CanSignIn() bool { return a.State != WebSignedIn }

// CanOpen reports whether the account's row opens its browser window here on
// claude.ai's usage page: it is read here.
func (a WebAccount) CanOpen() bool {
	return a.State == WebSignedIn && slices.Contains(a.Where, WebHere)
}

// Says is the account's state in a few words: signed in, and where
// ("signed in here", "signed in on MINI", "signed in here and on MINI"), or
// "sign in". Nothing in between (owner direction 2026-12-05: "you're
// either signed in or not signed in ... And signed in on this machine or
// another machine, or not. And that's all I care about"): a window open, a
// reading under way or one that failed, a sign-out and a window closed before
// the sign-in was done all say "sign in".
//
// Signed in, an account whose API credit waits for a Console sign-in (what
// is left of it is the Console's) says "sign in" too, on every machine: its
// row opens a window here to sign in to the Console, which counts wherever
// it is made (owner direction 2026-12-07: "It just needs to be signed in
// somewhere ... just say sign in, sign in, sign in").
func (a WebAccount) Says() string {
	if a.State != WebSignedIn || a.Summary.ConsoleSignIn {
		return webSignIn
	}
	here, others := false, []string(nil)
	for _, w := range a.Where {
		if w == WebHere {
			here = true
		} else if w = strings.TrimSpace(w); w != "" {
			others = append(others, w)
		}
	}
	on := clip(strings.Join(others, ", "), webWhereMax)
	switch {
	case here && on != "":
		return "signed in here and on " + on
	case on != "":
		return "signed in on " + on
	}
	return "signed in here"
}

// Tone is how a renderer colours a row's state.
type Tone int

const (
	ToneNone Tone = iota
	// ToneOK: nothing to do (read somewhere), with a green dot.
	ToneOK
	// ToneWarn: the row asks for something (a sign-in).
	ToneWarn
	// ToneBusy: something is in progress (a sign-in window is open).
	ToneBusy
)

func (a WebAccount) tone() Tone {
	if a.State == WebSignedIn && !a.Summary.ConsoleSignIn {
		return ToneOK
	}
	return ToneWarn
}

// ActWebSignIn is the first account row's action; row i runs ActWebSignIn+i
// (WebSignInAction).
const (
	ActWebSignIn    Action = 1000
	webSignInActMax        = 500
)

// WebSignInAction is the action of account row i.
func WebSignInAction(i int) Action {
	if i < 0 || i >= webSignInActMax {
		return ActNone
	}
	return ActWebSignIn + Action(i)
}

// WebSignIn is the account row an action belongs to.
func (a Action) WebSignIn() (i int, ok bool) {
	if a >= ActWebSignIn && a < ActWebSignIn+webSignInActMax {
		return int(a - ActWebSignIn), true
	}
	return 0, false
}

// webFold is the Claude section's disclosure state for its heading row.
func webFold(w WebSection) Fold {
	switch {
	case len(w.Accounts) == 0:
		return FoldNone
	case w.Open:
		return FoldOpen
	}
	return FoldClosed
}

// WebRows are the section's rows under its heading (the Claude provider
// row): one per account, on one line: the payer's tag and its name, its API
// credit and unused resets, and its sign-in state, in columns; none while
// the section is closed. A row that opens a window (a sign-in, or the usage
// page of an account read here) is an action row.
func WebRows(w WebSection) []PanelLine {
	if !w.Open || len(w.Accounts) == 0 {
		return nil
	}
	figures := false
	for _, a := range w.Accounts {
		figures = figures || a.Summary.figures() != ""
	}
	cells := make([][]string, len(w.Accounts))
	cols := []Col{{}, {Gap: "   "}}
	for i, a := range w.Accounts {
		cells[i] = []string{a.Summary.tagged(clip(strings.TrimSpace(a.Name), webNameMax)), a.Says()}
		if figures {
			cells[i] = []string{cells[i][0], a.Summary.figures(), cells[i][1]}
		}
	}
	if figures {
		cols = []Col{{}, {Right: true, Gap: "   "}, {Gap: "   "}}
	}
	text := Align(cells, cols)
	out := make([]PanelLine, 0, len(w.Accounts)+2)
	for _, i := range grouped(len(w.Accounts), func(i int) AccountSummary { return w.Accounts[i].Summary }) {
		if i < 0 {
			out = append(out, otherHeading())
			continue
		}
		a := w.Accounts[i]
		l := PanelLine{Text: settingsIndent + text[i], Kind: LineAction, Row: RowAccount, Tone: a.tone(), Chips: a.Summary.chips()}
		l.Cells[0], l.Cells[1] = clip(strings.TrimSpace(a.Name), webCellMax), a.Says()
		if a.CanSignIn() || a.CanOpen() || a.Summary.ConsoleSignIn {
			l.Action = WebSignInAction(i)
		}
		out = append(out, l)
	}
	if w.Error != "" {
		out = append(out, PanelLine{Text: settingsIndent + clip(strings.Join(strings.Fields(w.Error), " "), settingsErrMax), Kind: LineArmed})
	}
	return out
}

// webMark is the disclosure mark a monospace renderer shows after the
// Claude row's name.
func webMark(f Fold) string {
	switch f {
	case FoldOpen:
		return " " + settingsOpen
	case FoldClosed:
		return " " + settingsClosed
	}
	return ""
}

// FoldLabel is a folding row's text without its disclosure mark, for a
// renderer that draws the mark itself.
func FoldLabel(l PanelLine) string {
	if l.Fold == FoldNone {
		return l.Text
	}
	t := strings.TrimRight(l.Text, " ")
	for _, m := range []string{settingsOpen, settingsClosed} {
		if strings.HasSuffix(t, m) {
			return strings.TrimRight(t[:len(t)-len(m)], " ")
		}
	}
	return l.Text
}

// ActOthersToggle opens or closes the accounts under another provider's
// row: Others[i]'s row runs ActOthersToggle+i (OthersAction).
const (
	ActOthersToggle Action = 1600
	othersActMax           = 50
)

// OthersAction is the action of Others[i]'s row.
func OthersAction(i int) Action {
	if i < 0 || i >= othersActMax {
		return ActNone
	}
	return ActOthersToggle + Action(i)
}

// OthersToggle is the Others index an action opens or closes.
func (a Action) OthersToggle() (i int, ok bool) {
	if a >= ActOthersToggle && a < ActOthersToggle+othersActMax {
		return int(a - ActOthersToggle), true
	}
	return 0, false
}

// othersFold is a provider's disclosure state and its row's action: none
// when the fleet has no accounts of it.
func (w WebSection) othersFold(provider string) (Fold, Action) {
	for i, p := range w.Others {
		if p.Provider != provider || len(p.Accounts) == 0 {
			continue
		}
		if w.OthersOpen[provider] {
			return FoldOpen, OthersAction(i)
		}
		return FoldClosed, OthersAction(i)
	}
	return FoldNone, ActNone
}

// OtherRows are a provider's accounts under its row while it is open, one
// line each: the payer's tag and the name, then its API credit and unused
// resets (no website sign-in to show).
func OtherRows(w WebSection, provider string) []PanelLine {
	if !w.OthersOpen[provider] {
		return nil
	}
	var out []PanelLine
	for _, p := range w.Others {
		if p.Provider != provider {
			continue
		}
		cells := make([][]string, len(p.Accounts))
		for i, a := range p.Accounts {
			cells[i] = []string{a.Summary.tagged(clip(strings.TrimSpace(a.Name), webNameMax)), a.Summary.figures()}
		}
		text := Align(cells, []Col{{}, {Right: true, Gap: "   "}})
		for _, i := range grouped(len(p.Accounts), func(i int) AccountSummary { return p.Accounts[i].Summary }) {
			if i < 0 {
				out = append(out, otherHeading())
				continue
			}
			a := p.Accounts[i]
			l := PanelLine{Text: strings.TrimRight(settingsIndent+text[i], " "), Kind: LineDim, Row: RowAccount, Chips: a.Summary.chips()}
			l.Cells[0] = clip(strings.TrimSpace(a.Name), webCellMax)
			out = append(out, l)
		}
	}
	return out
}

// grouped is the order n accounts are listed in (owner direction 2026-12-05:
// "active on top, inactive under"; "sort them by most recently used ...
// within each provider"): those the page tracks first, then, after a -1 for
// the Other heading, those in its Other list. In each, the accounts in use
// (signed in to their tool somewhere now) come first, in the order given,
// then the rest, most recently read first.
func grouped(n int, sum func(int) AccountSummary) []int {
	order := make([]int, 0, n+1)
	var rest []int
	for i := range n {
		if sum(i).Other {
			rest = append(rest, i)
		} else {
			order = append(order, i)
		}
	}
	byUse := func(x, y int) int {
		a, b := sum(x), sum(y)
		switch {
		case a.InUse != b.InUse:
			if a.InUse {
				return -1
			}
			return 1
		case a.InUse:
			return 0
		}
		return b.Recent.Compare(a.Recent)
	}
	slices.SortStableFunc(order, byUse)
	slices.SortStableFunc(rest, byUse)
	if len(rest) > 0 {
		order = append(append(order, -1), rest...)
	}
	return order
}

// otherHeading heads the accounts the page does not track, as its own list
// is named.
func otherHeading() PanelLine {
	return PanelLine{Text: settingsIndent + "Other", Kind: LineDim}
}
