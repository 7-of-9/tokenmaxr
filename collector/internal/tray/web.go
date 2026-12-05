package tray

import (
	"slices"
	"strings"
	"unicode/utf8"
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
	// Lines are its lines on the dashboard (LineOf), shown under its row:
	// none until the app has read them.
	Lines []AccountLine
}

// OtherAccount is an account of another provider (Codex, Grok, ...): its
// name and its dashboard lines.
type OtherAccount struct {
	Name  string
	Lines []AccountLine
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
	WebHeading    = "Claude accounts"
	webSignInHere = "sign in here"
	webNameMax    = 30
	webWhereMax   = 26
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

// Says is the account's state in a few words: "signed in here",
// "signed in on MINI", "signed in here and on MINI", "sign in here",
// "signed out on MINI · sign in here", "sign-in window open",
// "sign-in window open on MINI", "being read on MINI", "blocked by
// claude.ai on MINI".
func (a WebAccount) Says() string {
	here, others := false, []string(nil)
	for _, w := range a.Where {
		if w == WebHere {
			here = true
		} else if w = strings.TrimSpace(w); w != "" {
			others = append(others, w)
		}
	}
	on := clip(strings.Join(others, ", "), webWhereMax)
	where := func(verb string) string {
		switch {
		case here && on != "":
			return verb + " here and on " + on
		case on != "":
			return verb + " on " + on
		}
		return verb + " here"
	}
	switch a.State {
	case WebSignedIn:
		return where("signed in")
	case WebSignedOut:
		if here && on == "" {
			return "signed out here · sign in again"
		}
		return where("signed out") + " · " + webSignInHere
	case WebOpening:
		if on == "" {
			// The collector reads a profile only once its window is closed
			// (owner report 2026-12-05: signed in, the row still said the
			// window was open, and nothing said to close it).
			return "close the window when signed in"
		}
		return where("sign-in window open")
	case WebReading:
		return where("being read")
	case WebTrouble:
		if a.Why != "" {
			return where(a.Why)
		}
	}
	return webSignInHere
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
	switch a.State {
	case WebSignedIn:
		return ToneOK
	case WebOpening, WebReading:
		return ToneBusy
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
// row): one per account, its name and state in two columns; none while the
// section is closed. A row that opens a window (a sign-in, or the usage page
// of an account read here) is an action row.
func WebRows(w WebSection) []PanelLine {
	if !w.Open || len(w.Accounts) == 0 {
		return nil
	}
	cells := make([][]string, len(w.Accounts))
	for i, a := range w.Accounts {
		cells[i] = []string{clip(strings.TrimSpace(a.Name), webNameMax), a.Says()}
	}
	text := Align(cells, []Col{{}, {Gap: "   "}})
	out := make([]PanelLine, 0, len(w.Accounts)+1)
	for i, a := range w.Accounts {
		l := PanelLine{Text: settingsIndent + text[i], Kind: LineAction, Row: RowAccount, Tone: a.tone()}
		l.Cells[0], l.Cells[1] = clip(strings.TrimSpace(a.Name), webCellMax), cells[i][1]
		if a.CanSignIn() || a.CanOpen() {
			l.Action = WebSignInAction(i)
		}
		out = append(out, l)
		out = append(out, lineRows(a.Lines)...)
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

// OtherRows are a provider's accounts under its row while it is open: each
// account's name, then its lines.
func OtherRows(w WebSection, provider string) []PanelLine {
	if !w.OthersOpen[provider] {
		return nil
	}
	var out []PanelLine
	for _, p := range w.Others {
		if p.Provider != provider {
			continue
		}
		for _, a := range p.Accounts {
			name := clip(strings.TrimSpace(a.Name), webCellMax)
			l := PanelLine{Text: settingsIndent + clip(strings.TrimSpace(a.Name), webNameMax), Kind: LineDim, Row: RowAccount}
			l.Cells[0] = name
			out = append(out, l)
			out = append(out, lineRows(a.Lines)...)
		}
	}
	return out
}

// compactRunes is how long a line's two rows may be together, as text, to
// be shown as one: an account with little to say takes one row.
const compactRunes = 60

// lineRows are an account's dashboard lines as rows: two each, one when
// both fit in one.
func lineRows(lines []AccountLine) []PanelLine {
	var out []PanelLine
	for _, ln := range lines {
		rows := [][]Chip{ln.Top, ln.Rest}
		if all := append(slices.Clone(ln.Top), ln.Rest...); len(all) <= MaxChips && utf8.RuneCountInString(ChipText(all)) <= compactRunes {
			rows = [][]Chip{all}
		}
		for _, chips := range rows {
			if len(chips) == 0 {
				continue
			}
			l := PanelLine{Text: settingsIndent + "  " + ChipText(chips), Kind: LineDim, Row: RowLimits}
			copy(l.Chips[:], chips)
			out = append(out, l)
		}
	}
	return out
}

