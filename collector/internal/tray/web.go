package tray

import (
	"slices"
	"strings"
)

// The Claude accounts section (owner direction 2026-12-04: "an expansion
// under Claude line to show me all Claude accounts in the fleet, and their
// respective web-signin-status, across the entire fleet"): under the Claude
// provider row, one row per Claude account of the fleet, with two cells
// for its two sign-ins (owner direction 2026-12-07: "on the column where you
// show APIs, if I'm not signed in, you need to say sign in console. And on
// the resets column ... sign in web"): the API cell, the Console's, and the
// resets cell, claude.ai's. Each says its figures once any machine of the
// fleet is signed in there, with that machine's name under them in small
// type (owner direction 2026-12-07, when the sign-ins moved to the owner's
// own Chrome, one account per machine: "I do need to see which machine I'm
// logged in on ... just put the machine name"), else asks for that sign-in.
// A click on the API cell opens the Console in Chrome here (its billing
// page, or its sign-in), anywhere else on the row claude.ai (its usage page,
// or its sign-in). The Claude row opens and closes the section.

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

// ChromeState is how this machine's link to the owner's Chrome stands
// (accountusage.ChromeLink), for the section's notice.
type ChromeState int

const (
	// ChromeOK: read, or nothing to say.
	ChromeOK ChromeState = iota
	// ChromeOff: Chrome's remote-debugging switch is off here (or Chrome
	// does not run): nothing can be read here.
	ChromeOff
	// ChromeAsking: Chrome asks the owner "Allow remote debugging?".
	ChromeAsking
	// ChromeRefused: the owner did not allow it.
	ChromeRefused
	// ChromeLost: the link to it ended while Chrome may still run.
	ChromeLost
)

// WebSection is the section as the app knows it.
type WebSection struct {
	// Open: the rows show (the app's state; open until closed).
	Open     bool
	Accounts []WebAccount
	// Here is this machine's name, for WebHere under a cell; HereWeb and
	// HereConsole the accounts its Chrome is signed in to on claude.ai and
	// the Console ("" none or not known); Chrome how reading it stands.
	Here, HereWeb, HereConsole string
	Chrome                     ChromeState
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
	webNameMax = 30
	// webCellMax is a name as a cell: a renderer that lays cells out cuts it
	// to the room there is.
	webCellMax = 64
)

// CanOpen reports whether the account's row opens its browser window here on
// claude.ai's usage page: it is read here.
func (a WebAccount) CanOpen() bool {
	return a.State == WebSignedIn && slices.Contains(a.Where, WebHere)
}

// webTip is the hover text of a resets cell whose account no machine reads
// on claude.ai; consoleTip of an API cell that knows nothing of its credit.
const (
	webTip     = "The resets held are read from claude.ai, which no machine's Chrome is signed in to for this account. Click to sign in to claude.ai in Chrome here; a sign-in on any machine counts."
	consoleTip = "What is left of the plan's API credit is read from the Claude Console (platform.claude.com), which no machine's Chrome is signed in to for this account. Click to sign in to the Console in Chrome here; a sign-in on any machine counts."
)

// oneAccountNote is added to a sign-in cell's note when Chrome here is
// signed in there as another account: one account per Chrome.
func oneAccountNote(site, other string) string {
	return " Chrome here is signed in to " + site + " as " + other + ": sign out there first, or sign in on another machine (one account per Chrome)."
}

// subMax bounds the machine names under a cell (a renderer that lays cells
// out cuts them to the room there is).
const subMax = 40

// machines names where, this machine as here.
func machines(where []string, here string) string {
	if here == "" {
		here = "this machine"
	}
	out := make([]string, 0, len(where))
	for _, m := range where {
		if m == WebHere {
			m = here
		}
		if m = strings.TrimSpace(m); m != "" && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return strings.Join(out, ", ")
}

// webCells are the account's chips with what its two cells say and do (row
// i's actions) in section w: the resets cell asks for the claude.ai sign-in
// while no machine reads the account there, the API cell for the Console's
// while nothing says what is left of its credit; each names under it the
// machines whose Chrome its figures come from.
func (a WebAccount) webCells(i int, w WebSection) [MaxChips]Chip {
	c := a.Summary.chips()
	if a.State != WebSignedIn {
		c[ChipFable] = Chip{}
		c[ChipWeekly] = Chip{Text: SignInWeb, Tone: ChipAsk, Tip: webTip}
		if w.HereWeb != "" && !strings.EqualFold(w.HereWeb, a.Name) {
			c[ChipWeekly].Tip += oneAccountNote("claude.ai", w.HereWeb)
		}
		if c[ChipAPI].Text == "" {
			// Nothing read of it anywhere: its Console sign-in is asked for too.
			c[ChipAPI] = Chip{Text: SignInConsole, Tone: ChipAsk, Tip: consoleTip}
		}
	}
	on := ""
	if a.State == WebSignedIn {
		on = machines(a.Where, w.Here)
	}
	for _, k := range []int{ChipFable, ChipWeekly} {
		if c[k].Text == "" {
			continue
		}
		c[k].Action = WebSignInAction(i)
		if a.State == WebSignedIn && c[k].Tip != "" {
			c[k].Tip += " · signed in on " + on + ". Click for claude.ai's usage page in Chrome here."
		}
	}
	if a.State == WebSignedIn {
		c[ChipWeekly].Sub = clip(on, subMax)
	}
	if api := &c[ChipAPI]; api.Text != "" {
		api.Action = ConsoleAction(i)
		switch {
		case api.Tone == ChipAsk:
			if w.HereConsole != "" && !strings.EqualFold(w.HereConsole, a.Name) {
				api.Tip += oneAccountNote("the Console", w.HereConsole)
			}
		case a.Summary.APIOn != "":
			api.Sub = clip(machines([]string{a.Summary.APIOn}, w.Here), subMax)
			api.Tip += " · signed in to the Console on " + api.Sub + ". Click for the Console's billing page in Chrome here."
		default:
			api.Tip += ". Click for the Console's billing page in Chrome here."
		}
	}
	return c
}

// ConsoleAsk reports whether row i's API cell asks for the Console sign-in.
func (a WebAccount) ConsoleAsk(w WebSection) bool {
	return a.webCells(0, w)[ChipAPI].Tone == ChipAsk
}

// Tone is how a renderer colours a row's state (the dictation rows').
type Tone int

const (
	ToneNone Tone = iota
	// ToneOK: nothing to do, with a green dot.
	ToneOK
	// ToneWarn: the row asks for something.
	ToneWarn
	// ToneBusy: something is in progress.
	ToneBusy
)

// ActWebSignIn is the first account row's action; row i runs ActWebSignIn+i
// (WebSignInAction): claude.ai's side. ActConsole+i is its API cell's
// (ConsoleAction): the Console's.
const (
	ActWebSignIn    Action = 1000
	webSignInActMax        = 500
	ActConsole      Action = 2000
	consoleActMax          = 500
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

// ConsoleAction is the action of account row i's API cell.
func ConsoleAction(i int) Action {
	if i < 0 || i >= consoleActMax {
		return ActNone
	}
	return ActConsole + Action(i)
}

// Console is the account row whose API cell an action is.
func (a Action) Console() (i int, ok bool) {
	if a >= ActConsole && a < ActConsole+consoleActMax {
		return int(a - ActConsole), true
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
// row): one per account, on one line: the payer's tag and its name, then
// its API cell and its resets cell, in columns; none while the section is
// closed. Every row is an action row: claude.ai's side of the account.
func WebRows(w WebSection) []PanelLine {
	if !w.Open || len(w.Accounts) == 0 {
		return nil
	}
	api := false
	for _, a := range w.Accounts {
		api = api || a.Summary.API.Text != ""
	}
	cells := make([][]string, len(w.Accounts))
	chips := make([][MaxChips]Chip, len(w.Accounts))
	tall := false
	for i, a := range w.Accounts {
		chips[i] = a.webCells(i, w)
		api = api || chips[i][ChipAPI].Text != ""
		tall = tall || chips[i][ChipAPI].Sub != "" || chips[i][ChipWeekly].Sub != ""
	}
	for i, a := range w.Accounts {
		s := a.Summary
		s.API, s.Fable, s.Weekly = chips[i][ChipAPI], chips[i][ChipFable], chips[i][ChipWeekly]
		// A monospace renderer has no second line: the machines follow.
		cells[i] = []string{s.tagged(clip(strings.TrimSpace(a.Name), webNameMax)), withSub(s.resets(), s.Weekly.Sub)}
		if api {
			cells[i] = []string{cells[i][0], withSub(s.API.Text, s.API.Sub), cells[i][1]}
		}
	}
	cols := []Col{{}, {Gap: "   "}}
	if api {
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
		l := PanelLine{Text: strings.TrimRight(settingsIndent+text[i], " "), Kind: LineAction, Row: RowAccount, Chips: chips[i], Action: WebSignInAction(i), Tall: tall,
			Copy: emailToCopy(a.Name)}
		l.Cells[0] = clip(strings.TrimSpace(a.Name), webCellMax)
		out = append(out, l)
	}
	if n := chromeNotice(w.Chrome); n.Text != "" {
		out = append(out, n)
	}
	if w.Error != "" {
		out = append(out, PanelLine{Text: settingsIndent + clip(strings.Join(strings.Fields(w.Error), " "), settingsErrMax), Kind: LineArmed})
	}
	return out
}

// withSub is a cell's text with the machines under it, for a monospace
// renderer: "API $98.63 left @ STUDIO".
func withSub(text, sub string) string {
	if sub == "" || text == "" {
		return text
	}
	return text + " @ " + sub
}

// ActChrome is the Chrome notice's action: open Chrome's remote-debugging
// switch, or ask Chrome again after a refusal or a lost link.
const ActChrome Action = 1700

// chromeNotice is the line under the accounts that says Chrome here cannot
// be read, and what to do; none while it can.
func chromeNotice(c ChromeState) PanelLine {
	text := ""
	switch c {
	case ChromeOff:
		text = "Chrome here can't be read: turn on its remote debugging ›"
	case ChromeAsking:
		text = "Chrome here asks \u201cAllow remote debugging?\u201d: click Allow"
		return PanelLine{Text: settingsIndent + text, Kind: LineDim}
	case ChromeRefused:
		text = "Chrome here was not allowed to be read: ask again ›"
	case ChromeLost:
		text = "Chrome here is no longer read: connect again ›"
	default:
		return PanelLine{}
	}
	return PanelLine{Text: settingsIndent + text, Kind: LineAction, Action: ActChrome}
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

// ActCopyName is the first drawn row's name cell's action; the name of
// row i (of the rows as drawn) is ActCopyName+i (CopyAction): a click copies
// its email (ClickCopy).
const (
	ActCopyName Action = 3000
	copyActMax         = 1000
)

// CopyAction is the action of the name cell of drawn row i.
func CopyAction(i int) Action {
	if i < 0 || i >= copyActMax {
		return ActNone
	}
	return ActCopyName + Action(i)
}

// CopyRow is the drawn row whose name an action copies.
func (a Action) CopyRow() (i int, ok bool) {
	if a >= ActCopyName && a < ActCopyName+copyActMax {
		return int(a - ActCopyName), true
	}
	return 0, false
}

// emailToCopy is an account's name as a click on it copies it: an email
// whole; nothing for a name that is not one ("account 1a2b3c4d").
func emailToCopy(name string) string {
	name = strings.TrimSpace(name)
	if !strings.Contains(name, "@") || strings.ContainsAny(name, " \t\n") {
		return ""
	}
	return name
}

// CopyTip is the note on an account's name.
func CopyTip(email string) string { return email + " · click to copy" }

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
			l := PanelLine{Text: strings.TrimRight(settingsIndent+text[i], " "), Kind: LineDim, Row: RowAccount, Chips: a.Summary.chips(),
				Copy: emailToCopy(a.Name)}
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
