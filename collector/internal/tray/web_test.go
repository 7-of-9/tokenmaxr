package tray

import (
	"strings"
	"testing"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/recent"
)

func webInput() Input {
	in := popupInput()
	in.Web = WebSection{Open: true, Accounts: []WebAccount{
		{Name: "a@example.com", State: WebSignedIn, Where: []string{WebHere}},
		{Name: "b@example.com", State: WebSignedIn, Where: []string{"MINI"}},
		{Name: "c@example.com", State: WebNeeded},
	}}
	return in
}

func TestWebAccountSays(t *testing.T) {
	cases := []struct {
		a    WebAccount
		want string
		can  bool
	}{
		{WebAccount{State: WebSignedIn, Where: []string{WebHere}}, "signed in here", false},
		{WebAccount{State: WebSignedIn, Where: []string{"MINI"}}, "signed in on MINI", false},
		{WebAccount{State: WebSignedIn, Where: []string{WebHere, "MINI", "TOWER"}}, "signed in here and on MINI, TOWER", false},
		// Anything but signed in is "sign in here", whatever is under way.
		{WebAccount{State: WebNeeded}, "sign in here", true},
		{WebAccount{State: WebSignedOut, Where: []string{"MINI"}}, "sign in here", true},
		{WebAccount{State: WebSignedOut, Where: []string{WebHere}}, "sign in here", true},
		{WebAccount{State: WebOpening}, "sign in here", true},
		{WebAccount{State: WebOpening, Where: []string{"MINI"}}, "sign in here", true},
		{WebAccount{State: WebReading, Where: []string{WebHere}}, "sign in here", true},
		{WebAccount{State: WebTrouble, Where: []string{"MINI"}, Why: "blocked by claude.ai"}, "sign in here", true},
		// Many machines never widen the row past the sheet.
		{WebAccount{State: WebSignedIn, Where: []string{"ONE-LONG-MACHINE", "TWO-LONG-MACHINE", "THREE"}}, "signed in on ONE-LONG-MACHINE, TWO-LON…", false},
		// What is left of its API credit waits for a Console sign-in: where to do it.
		{WebAccount{State: WebSignedIn, Where: []string{WebHere, "MINI"}, Summary: AccountSummary{ConsoleSignIn: true}}, "sign in to the Console here", false},
		{WebAccount{State: WebSignedIn, Where: []string{"MINI"}, Summary: AccountSummary{ConsoleSignIn: true}}, "sign in to the Console on MINI", false},
		{WebAccount{State: WebNeeded, Summary: AccountSummary{ConsoleSignIn: true}}, "sign in here", true},
	}
	for _, c := range cases {
		if got := c.a.Says(); got != c.want || c.a.CanSignIn() != c.can {
			t.Errorf("%+v: %q (can sign in %v), want %q (%v)", c.a, got, c.a.CanSignIn(), c.want, c.can)
		}
	}
	// Read here, the row opens the account's own window; read elsewhere only,
	// there is nothing to open here.
	for _, c := range []struct {
		a    WebAccount
		want bool
	}{
		{WebAccount{State: WebSignedIn, Where: []string{WebHere}}, true},
		{WebAccount{State: WebSignedIn, Where: []string{WebHere, "MINI"}}, true},
		{WebAccount{State: WebSignedIn, Where: []string{"MINI"}}, false},
		{WebAccount{State: WebSignedOut, Where: []string{WebHere}}, false},
		{WebAccount{State: WebNeeded}, false},
	} {
		if c.a.CanOpen() != c.want {
			t.Errorf("%+v: can open %v, want %v", c.a, c.a.CanOpen(), c.want)
		}
	}
}

// The Claude row heads the section: it opens and closes it, and the
// accounts follow it; the rows that need a sign-in, and those read here (they
// open the account's usage page), are actions.
func TestWebRowsUnderTheClaudeRow(t *testing.T) {
	in := webInput()
	in.Providers = append(in.Providers, recent.Summary{Provider: "openai", LastTS: now.Add(-9 * time.Hour), LastTokens: 5, PastDay: 5, PastMonth: 5})
	rows := Popup(Evaluate(in))
	text := SheetText(rows, "")
	want := strings.Join([]string{
		"Claude ▼   8 h ago   +787K  │   24h 194M   30d 13.5B   [click: claude-accounts]",
		"  a@example.com   signed in here   [action: claude-sign-in-0]",
		"  b@example.com   signed in on MINI",
		"  c@example.com   sign in here   [action: claude-sign-in-2]",
		"OpenAI     9 h ago      +5  │   24h    5   30d     5",
	}, "\n")
	if !strings.Contains(text, want) {
		t.Fatalf("rows:\n%s\nwant:\n%s", text, want)
	}
	i := RowOf(rows, ActWebToggle)
	if i < 0 || rows[i].Row != RowProvider || rows[i].Fold != FoldOpen || rows[i].Cells[0] != "Claude" || rows[i].Key != "anthropic" {
		t.Fatalf("the Claude row: %+v", rows[i])
	}
	// The age and +value spans are still exactly those cells.
	r := []rune(rows[i].Text)
	if string(r[rows[i].Age:rows[i].AgeEnd]) != "8 h ago" || string(r[rows[i].Hi:rows[i].HiEnd]) != "+787K" {
		t.Fatalf("spans: %q %q", string(r[rows[i].Age:rows[i].AgeEnd]), string(r[rows[i].Hi:rows[i].HiEnd]))
	}
	acct := rows[i+3]
	if acct.Row != RowAccount || acct.Tone != ToneWarn || acct.Cells != [5]string{"c@example.com", "sign in here"} || !acct.Hoverable() {
		t.Fatalf("an account that needs a sign-in: %+v", acct)
	}
	if ok := rows[i+1]; ok.Tone != ToneOK || !ok.Hoverable() {
		t.Fatalf("an account read here opens its usage page: %+v", ok)
	}
	if far := rows[i+2]; far.Tone != ToneOK || far.Clickable() || far.Hoverable() {
		t.Fatalf("an account read on another machine only does nothing here: %+v", far)
	}

	// Closed: the heading only, with the closed mark.
	in.Web.Open = false
	closed := SheetText(Popup(Evaluate(in)), "")
	if !strings.Contains(closed, "Claude ►   8 h ago") || strings.Contains(closed, "example.com") {
		t.Fatalf("closed:\n%s", closed)
	}
	// No accounts: the Claude row is a plain row.
	in.Web = WebSection{Open: true}
	for _, l := range Popup(Evaluate(in)) {
		if l.Action == ActWebToggle || l.Fold != FoldNone && l.Row == RowProvider {
			t.Fatalf("no accounts, yet %+v", l)
		}
	}
	// The pinned panel never lists them.
	if s := SheetText(Panel(Evaluate(webInput())), ""); strings.Contains(s, "example.com") || strings.Contains(s, "▼") {
		t.Fatalf("panel:\n%s", s)
	}
}

// A machine with no Claude usage of its own still lists the fleet's
// accounts, under a heading of their own; a window that did not open says so.
func TestWebRowsWithoutAClaudeRow(t *testing.T) {
	in := webInput()
	in.Providers = nil
	in.Web.Error = "The sign-in window did not open: no browser"
	text := SheetText(Popup(Evaluate(in)), "")
	want := "----\nClaude accounts ▼   [action: claude-accounts]\n  a@example.com   signed in here   [action: claude-sign-in-0]\n"
	if !strings.Contains(text, want) || !strings.Contains(text, "  The sign-in window did not open: no browser\n") {
		t.Fatalf("rows:\n%s", text)
	}
}

func TestWebSignInActions(t *testing.T) {
	for _, i := range []int{0, 7, webSignInActMax - 1} {
		a := WebSignInAction(i)
		if got, ok := a.WebSignIn(); !ok || got != i || a.Stays() {
			t.Errorf("row %d: action %v gives %d, %v", i, a, got, ok)
		}
	}
	if WebSignInAction(-1) != ActNone || WebSignInAction(webSignInActMax) != ActNone {
		t.Error("rows out of range must have no action")
	}
	for _, a := range []Action{ActNone, ActQuit, ActWebToggle, ActAdvanced} {
		if _, ok := a.WebSignIn(); ok {
			t.Errorf("%v is not an account row", a)
		}
	}
	if !ActWebToggle.Stays() {
		t.Error("the heading works in place")
	}
	// A click on an account's row closes the popup and runs it.
	st := PopupState{}
	if res := ClickPopup(&st, WebSignInAction(2)); res.Run != WebSignInAction(2) || !res.Close {
		t.Errorf("click: %+v", res)
	}
}

func TestFoldLabel(t *testing.T) {
	for _, c := range []struct {
		l    PanelLine
		want string
	}{
		{PanelLine{Text: "Settings ►", Fold: FoldClosed}, "Settings"},
		{PanelLine{Text: "Settings ▼", Fold: FoldOpen}, "Settings"},
		{PanelLine{Text: "Claude accounts ▼", Fold: FoldOpen}, "Claude accounts"},
		{PanelLine{Text: "Quit"}, "Quit"},
		{PanelLine{Text: "No mark", Fold: FoldOpen}, "No mark"},
	} {
		if got := FoldLabel(c.l); got != c.want {
			t.Errorf("%q: %q, want %q", c.l.Text, got, c.want)
		}
	}
}

// The styled sheet: the rows that open something else become the bar's
// buttons, the provider table gets its labels, and everything else is the
// model's row, in order.
func TestStyled(t *testing.T) {
	lines := Popup(Evaluate(webInput()))
	rows, pills := Styled(lines)
	if len(pills) != 2 || pills[0] != (Pill{"dashboard", ActDashboard}) || pills[1] != (Pill{"log", ActOpenLog}) {
		t.Fatalf("pills %+v", pills)
	}
	text := SheetText(rows, "")
	if strings.Contains(text, DashboardText) || strings.Contains(text, "Open log") {
		t.Fatalf("the buttons' rows stay out:\n%s", text)
	}
	head := -1
	for i, l := range rows {
		if l.Row == RowHead {
			head = i
		}
	}
	if head < 0 || rows[head].Cells != styledHead || rows[head+1].Kind != LineRule || rows[head+2].Row != RowProvider {
		t.Fatalf("the labels go above the table's rule:\n%s", text)
	}
	if len(rows) != len(lines)-2+1 {
		t.Fatalf("%d rows from %d lines", len(rows), len(lines))
	}
	// No heading, nothing to style; no providers, no labels.
	if r, p := Styled(lines[3:]); len(r) != len(lines)-3 || p != nil {
		t.Fatalf("no heading: %d rows, %v", len(r), p)
	}
	in := webInput()
	in.Providers, in.Web = nil, WebSection{}
	for _, l := range first(Styled(Popup(Evaluate(in)))) {
		if l.Row == RowHead {
			t.Fatal("labels without a table")
		}
	}
	// The table's columns fit the sheet.
	if StyledAgeCol >= StyledLatestEnd || StyledLatestEnd >= StyledDayEnd || StyledDayEnd >= StyledMonthEnd || StyledMonthEnd != StyledCols {
		t.Fatal("columns out of order")
	}
}

func first(rows []PanelLine, _ []Pill) []PanelLine { return rows }

// With a navigation bar the heading is the bar's height, the header's other
// lines are plain lines with no icon beside them, and links are hit by
// column from the padding.
func TestMetricsNav(t *testing.T) {
	rows, _ := Styled(Popup(Evaluate(webInput())))
	m := Metrics{Pad: 20, LineH: 24, RuleH: 17, ActionH: 32, CharW: 8, Nav: 48}
	if m.RowH(rows[0]) != 48 || m.RowH(rows[1]) != 24 || m.RowH(rows[2]) != 24 {
		t.Fatalf("header rows %d %d %d", m.RowH(rows[0]), m.RowH(rows[1]), m.RowH(rows[2]))
	}
	if b := m.Brand(rows); b != (Brand{}) {
		t.Fatalf("no icon column with a bar: %+v", b)
	}
	// The account line's repository link, "tokenmaxr-usage" from column 16.
	y := m.RowTop(rows, 2) + 5
	if a := m.LinkAt(rows, 20+16*8+1, y); a != ActDashboard {
		t.Fatalf("link at its first column: %v", a)
	}
	if a := m.LinkAt(rows, 20+15*8, y); a != ActNone {
		t.Fatalf("before the link: %v", a)
	}
	var head, acct, action PanelLine
	for _, l := range rows {
		switch {
		case l.Row == RowHead:
			head = l
		case l.Row == RowAccount:
			acct = l
		case l.Action == ActQuit:
			action = l
		}
	}
	if m.RowH(head) != 24+10 || m.RowH(acct) != 28 || m.RowH(action) != 32 {
		t.Fatalf("labels %d, account %d, action %d", m.RowH(head), m.RowH(acct), m.RowH(action))
	}
	// Without a bar the branded header is as it was.
	m.Nav = 0
	if m.RowH(rows[0]) != 24+m.HeaderH() || m.Brand(rows).Rows != 3 {
		t.Fatalf("branded header: %d, %+v", m.RowH(rows[0]), m.Brand(rows))
	}
}
