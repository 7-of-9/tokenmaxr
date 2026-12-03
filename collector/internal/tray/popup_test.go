package tray

import (
	"strings"
	"testing"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/recent"
)

func popupInput() Input {
	in := ok()
	in.GitHub, in.GitHubLogin, in.PagesURL = "7-of-9/tokenmaxr-usage", "7-of-9", "https://7-of-9.github.io/tokenmaxr-usage/"
	in.Providers = []recent.Summary{
		{Provider: "anthropic", LastTS: now.Add(-8 * time.Hour), LastTokens: 787_000, PastDay: 194_000_000, PastMonth: 13_500_000_000},
	}
	return in
}

func TestPopupRows(t *testing.T) {
	v := Evaluate(popupInput())
	got := Popup(v)
	want := []PanelLine{
		{Text: "● tokenmaxr · STUDIO", Kind: LineOK, HiEnd: 1, Header: true},
		{Text: "Up to date", Kind: LineDim, Header: true, Row: RowStatus},
		{Text: "GitHub 7-of-9 → tokenmaxr-usage · API d0m1.com: sent 12s ago", Kind: LineDim, Links: [2]Link{{From: 16, To: 31, Action: ActDashboard}}, Header: true},
		{Kind: LineRule},
		{Text: "Claude   8 h ago   +787K  │   24h 194M   30d 13.5B", Kind: LineText, Hi: 19, HiEnd: 24, Quiet: true, Age: 9, AgeEnd: 16,
			Row: RowProvider, Key: "anthropic", Cells: [5]string{"Claude", "8 h ago", "+787K", "194M", "13.5B"}},
		{Kind: LineRule},
		{Text: "Open GitHub dashboard", Kind: LineAction, Action: ActDashboard},
		{Text: "Settings ►", Kind: LineAction, Action: ActSettingsToggle, Fold: FoldClosed},
		{Text: "Open log", Kind: LineAction, Action: ActOpenLog},
		{Text: "Quit", Kind: LineAction, Action: ActQuit},
		{Text: "dev build", Kind: LineDim, Row: RowFoot},
	}
	if len(got) != len(want) {
		t.Fatalf("%d rows, want %d:\n%s", len(got), len(want), SheetText(got, ""))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d\n got %+v\nwant %+v", i, got[i], want[i])
		}
	}
	// The popup's content is the pinned panel's, line for line.
	for i, l := range Panel(v) {
		if l.Text != got[i].Text || l.Kind != got[i].Kind || l.Hi != got[i].Hi {
			t.Errorf("row %d differs from the panel: %+v vs %+v", i, got[i], l)
		}
	}
	// Only the action rows highlight; the identity row is clickable too.
	for _, l := range got {
		hover := l.Kind == LineAction
		if l.Hoverable() != hover {
			t.Errorf("%q hoverable %v", l.Text, l.Hoverable())
		}
		click := hover || l.Action == ActCopyFleet
		if l.Clickable() != click {
			t.Errorf("%q clickable %v", l.Text, l.Clickable())
		}
	}

	// No Pin, Unpin or Sync row in any state (pinned, ticking, not
	// enrolled); not publishing to GitHub, no copy or dashboard either.
	in := popupInput()
	in.Pinned, in.Ticking, in.TickStarted = true, true, now
	unenrolled := popupInput()
	unenrolled.Enrolled, unenrolled.GitHub = false, ""
	for _, rows := range [][]PanelLine{Popup(Evaluate(in)), Popup(Evaluate(unenrolled))} {
		for _, l := range rows {
			switch {
			case l.Action == ActPin || l.Action == ActUnpin || l.Action == ActSyncNow,
				l.Text == "Pin to screen" || l.Text == "Unpin" || l.Text == "Sync now":
				t.Errorf("removed row is back %+v", l)
			}
		}
	}
	for _, l := range Popup(Evaluate(unenrolled)) {
		if l.Action == ActCopyFleet || l.Action == ActDashboard {
			t.Errorf("unenrolled row %+v", l)
		}
	}
}

func TestPopupView(t *testing.T) {
	base := Popup(Evaluate(popupInput()))
	// Nothing selected: the rows as they are.
	for i, l := range PopupView(base, PopupState{}) {
		if l != base[i] {
			t.Fatalf("row %d changed: %+v", i, l)
		}
	}
	v := PopupView(base, PopupState{Sel: ActOpenLog, Copied: true})
	var sel []string
	for _, l := range v {
		if l.Selected {
			sel = append(sel, l.Text)
		}
	}
	if strings.Join(sel, ",") != "Open log" {
		t.Errorf("selected %q", sel)
	}
	for _, l := range v {
		if l.Action == ActCopyFleet || strings.Contains(l.Text, "fleet") {
			t.Fatalf("redundant footer remains: %+v", l)
		}
	}
	quitRow := func(lines []PanelLine) PanelLine {
		for _, l := range lines {
			if l.Action == ActQuit {
				return l
			}
		}
		t.Fatal("no Quit row")
		return PanelLine{}
	}
	q := PopupView(base, PopupState{Sel: ActQuit, QuitArmed: true})
	if armed := quitRow(q); armed.Text != QuitArmedText || armed.Kind != LineArmed || !armed.Selected || !armed.Hoverable() {
		t.Errorf("armed quit %+v", armed)
	}
	if foot := q[len(q)-1]; foot.Kind != LineDim || foot.Selected || foot.Hoverable() {
		t.Errorf("the build footer must stay inert while Quit is armed: %+v", foot)
	}
	if quitRow(base).Text != "Quit" {
		t.Error("PopupView changed its input")
	}
}

func TestPopupNav(t *testing.T) {
	rows := Popup(Evaluate(popupInput()))
	order := []Action{ActDashboard, ActSettingsToggle, ActOpenLog, ActQuit}
	cases := []struct {
		sel  Action
		dir  int
		want Action
	}{
		{ActNone, 1, ActDashboard},
		{ActNone, -1, ActQuit},
		{ActDashboard, 1, ActSettingsToggle},
		{ActQuit, 1, ActDashboard}, // wraps
		{ActDashboard, -1, ActQuit},
		{ActOpenLog, -1, ActSettingsToggle},
		{ActCopyFleet, 1, ActDashboard}, // not a hover row: starts over
		{ActOpenLog, 0, ActOpenLog},
	}
	for _, c := range cases {
		if got := PopupNav(rows, c.sel, c.dir); got != c.want {
			t.Errorf("PopupNav(%s, %d) = %s, want %s", c.sel, c.dir, got, c.want)
		}
	}
	// Down through every row and back to the start.
	sel := ActNone
	for i := range len(order) + 1 {
		sel = PopupNav(rows, sel, 1)
		if want := order[i%len(order)]; sel != want {
			t.Fatalf("step %d: %s, want %s", i, sel, want)
		}
	}
	if got := PopupNav(nil, ActNone, 1); got != ActNone {
		t.Errorf("no rows: %s", got)
	}
}

func TestPopupHitTest(t *testing.T) {
	rows := Popup(Evaluate(popupInput()))
	m := Metrics{Pad: 12, LineH: 20, RuleH: 9, ActionH: 28}
	// heading, status, account (header lines, 8 taller), rule, Claude, rule, 4 actions, build footer.
	if h := m.Height(rows); h != 12+28+28+28+9+20+9+4*28+20+12 {
		t.Fatalf("height %d", h)
	}
	if top := m.RowTop(rows, 6); top != 12+28+28+28+9+20+9 {
		t.Fatalf("first action at %d", top)
	}
	first := m.RowTop(rows, 6) // 110
	cases := []struct {
		y            int
		click, hover Action
	}{
		{0, ActNone, ActNone},  // padding
		{11, ActNone, ActNone}, // padding
		{12, ActNone, ActNone}, // status
		{first, ActDashboard, ActDashboard},
		{first + 27, ActDashboard, ActDashboard},
		{first + 28, ActSettingsToggle, ActSettingsToggle},
		{first + 2*28 + 5, ActOpenLog, ActOpenLog},
		{first + 3*28, ActQuit, ActQuit},
		{first + 3*28 + 27, ActQuit, ActQuit},
		{first + 4*28, ActNone, ActNone}, // build footer
		{-5, ActNone, ActNone},
	}
	for _, c := range cases {
		if got := m.ActionAt(rows, c.y); got != c.click {
			t.Errorf("ActionAt(%d) = %s, want %s", c.y, got, c.click)
		}
		if got := m.HoverAt(rows, c.y); got != c.hover {
			t.Errorf("HoverAt(%d) = %s, want %s", c.y, got, c.hover)
		}
	}
}

func TestPopupClick(t *testing.T) {
	var st PopupState
	if !HoverPopup(&st, ActPin) || st.Sel != ActPin {
		t.Fatalf("hover %+v", st)
	}
	if HoverPopup(&st, ActPin) {
		t.Fatal("hover unchanged")
	}
	st.QuitArmed = true
	if !HoverPopup(&st, ActOpenLog) || st.QuitArmed || st.Sel != ActOpenLog {
		t.Fatalf("leaving quit: %+v", st)
	}

	st = PopupState{}
	if r := ClickPopup(&st, ActNone); r != (PopupClick{}) {
		t.Fatalf("miss %+v", r)
	}
	r := ClickPopup(&st, ActCopyFleet)
	if !st.Copied || !r.ArmCopied || !r.Redraw || r.Close || r.Run != ActCopyFleet {
		t.Fatalf("copy %+v %+v", r, st)
	}
	r = ClickPopup(&st, ActQuit)
	if !st.QuitArmed || st.Sel != ActQuit || r.Run != ActNone || !r.ArmQuit || !r.Redraw || r.Close {
		t.Fatalf("arm %+v %+v", r, st)
	}
	r = ClickPopup(&st, ActQuit)
	if r.Run != ActQuitNow || !r.Close || r.Redraw {
		t.Fatalf("quit %+v", r)
	}
	st = PopupState{}
	r = ClickPopup(&st, ActSyncNow)
	if r.Run != ActSyncNow || !r.Close || r.Redraw {
		t.Fatalf("sync %+v", r)
	}
	st.Copied, st.QuitArmed = true, true
	if !ClearCopied(&st) || st.Copied || ClearCopied(&st) {
		t.Fatal("clear copied")
	}
	if !DisarmQuit(&st) || st.QuitArmed || DisarmQuit(&st) {
		t.Fatal("disarm")
	}
}

func TestFlipScreen(t *testing.T) {
	// A 1000-point primary screen, menu bar 24, dock 80, icon in the bar.
	const flip = 1000
	mon := FlipDown(0, 0, 1440, 1000, flip)
	work := FlipDown(0, 80, 1440, 896, flip)
	anchor := FlipDown(1200, 976, 24, 24, flip)
	if mon.Top != 0 || mon.Bottom != 1000 || work.Top != 24 || work.Bottom != 920 {
		t.Fatalf("screen mon %+v work %+v", mon, work)
	}
	if anchor.Top != 0 || anchor.Bottom != 24 {
		t.Fatalf("anchor %+v", anchor)
	}
	const w, h, gap = 400, 300, 8
	x, top := PopupPos(anchor, mon, work, w, h, gap)
	ox, oy := FlipUp(x, top, h, flip)
	// Centred on the icon, 8 points under the menu bar.
	if x != 1212-w/2 || oy != 976-gap-h || ox != x {
		t.Fatalf("popup at %d,%d (y-down top %d)", ox, oy, top)
	}
}

func TestPopupPos(t *testing.T) {
	mon := Rect{0, 0, 1920, 1080}
	const w, h, gap = 400, 300, 8
	cases := []struct {
		name   string
		anchor Rect
		mon    Rect
		work   Rect
		x, y   int
		edge   Edge
	}{
		// Bottom taskbar, icon near the right: above the taskbar, centred
		// on the icon, then pulled inside the right edge.
		{"bottom, right corner", Rect{1800, 1044, 1824, 1068}, mon, Rect{0, 0, 1920, 1032}, 1920 - gap - w, 1032 - gap - h, EdgeBottom},
		{"bottom, centred", Rect{900, 1044, 924, 1068}, mon, Rect{0, 0, 1920, 1032}, 912 - w/2, 1032 - gap - h, EdgeBottom},
		// The click point alone (no icon rectangle).
		{"bottom, cursor only", Rect{1000, 1050, 1000, 1050}, mon, Rect{0, 0, 1920, 1032}, 1000 - w/2, 1032 - gap - h, EdgeBottom},
		// An icon in the overflow flyout, above the taskbar: above the icon.
		{"bottom, overflow flyout", Rect{1700, 900, 1732, 932}, mon, Rect{0, 0, 1920, 1032}, 1920 - gap - w, 900 - gap - h, EdgeBottom},
		{"top", Rect{1800, 10, 1824, 34}, mon, Rect{0, 48, 1920, 1080}, 1920 - gap - w, 48 + gap, EdgeTop},
		{"left", Rect{10, 900, 34, 924}, mon, Rect{48, 0, 1920, 1080}, 48 + gap, 912 - h/2, EdgeLeft},
		{"left, middle", Rect{10, 500, 34, 524}, mon, Rect{48, 0, 1920, 1080}, 48 + gap, 512 - h/2, EdgeLeft},
		{"right", Rect{1890, 1000, 1914, 1024}, mon, Rect{0, 0, 1872, 1080}, 1872 - gap - w, 1080 - gap - h, EdgeRight},
		// Auto-hidden taskbar: the work area is the monitor; the nearest
		// edge to the icon decides.
		{"autohide bottom", Rect{1800, 1060, 1824, 1080}, mon, mon, 1920 - gap - w, 1060 - gap - h, EdgeBottom},
		{"autohide right", Rect{1900, 600, 1920, 624}, mon, mon, 1900 - gap - w, 612 - h/2, EdgeRight},
		// A second monitor to the left, with negative coordinates.
		{"second monitor", Rect{-200, 1044, -176, 1068}, Rect{-1920, 0, 0, 1080}, Rect{-1920, 0, 0, 1032}, -gap - w, 1032 - gap - h, EdgeBottom},
		// A popup taller than the work area keeps its top on screen.
		{"too tall", Rect{900, 1044, 924, 1068}, Rect{0, 0, 1920, 280}, Rect{0, 0, 1920, 240}, 912 - w/2, gap, EdgeBottom},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if e := TaskbarEdge(c.anchor, c.mon, c.work); e != c.edge {
				t.Errorf("edge %d, want %d", e, c.edge)
			}
			x, y := PopupPos(c.anchor, c.mon, c.work, w, h, gap)
			if x != c.x || y != c.y {
				t.Errorf("at %d,%d, want %d,%d", x, y, c.x, c.y)
			}
			if c.name != "too tall" && (x < c.work.Left || y < c.work.Top || x+w > c.work.Right || y+h > c.work.Bottom) {
				t.Errorf("%d,%d %dx%d is off the work area %+v", x, y, w, h, c.work)
			}
		})
	}
}

// Opening Settings in a popup above a bottom taskbar keeps the heading
// under the pointer: the popup grows downward from it while it fits, and
// is pushed up only as far as the work area needs.
func TestKeepRowY(t *testing.T) {
	m := Metrics{Pad: 16, LineH: 20, RuleH: 15, ActionH: 28}
	work := Rect{0, 0, 1920, 1032}
	const gap = 8
	closed := SettingsRows(View{Settings: SettingsState{CanSwitch: true}})
	open := SettingsRows(View{Publishing: true, Settings: SettingsState{Open: true, CanSwitch: true}})
	lines := func(s []PanelLine) []PanelLine {
		return append([]PanelLine{{Text: "a"}, {Text: "b"}}, append(s, PanelLine{Text: "Quit", Kind: LineAction, Action: ActQuit})...)
	}
	before, after := lines(closed), lines(open)
	i, j := RowOf(before, ActSettingsToggle), RowOf(after, ActSettingsToggle)
	if i < 0 || j != i {
		t.Fatalf("heading at %d, then %d", i, j)
	}
	// Opened from high on the screen: the heading stays put.
	top := 300
	rowY := top + m.RowTop(before, i)
	y := KeepRowY(rowY, m.RowTop(after, j), m.Height(after), work, gap)
	if y+m.RowTop(after, j) != rowY {
		t.Fatalf("heading moved from %d to %d", rowY, y+m.RowTop(after, j))
	}
	// Opened just above the taskbar: pushed up to fit, never below it.
	top = work.Bottom - gap - m.Height(before)
	y = KeepRowY(top+m.RowTop(before, i), m.RowTop(after, j), m.Height(after), work, gap)
	if y+m.Height(after) != work.Bottom-gap {
		t.Fatalf("bottom at %d, want %d", y+m.Height(after), work.Bottom-gap)
	}
	if RowOf(after, ActStopPublishingNow) != RowOf(after, ActStopPublishing) || RowOf(after, ActNone) != -1 {
		t.Fatal("RowOf")
	}
}

func TestSheetText(t *testing.T) {
	rows := PopupView(Popup(Evaluate(popupInput())), PopupState{Sel: ActSettingsToggle})
	got := SheetText(rows, "  ")
	for _, want := range []string{
		"  ----\n",
		"  ● tokenmaxr · STUDIO\n",
		"  Open GitHub dashboard   [action: dashboard]\n",
		"  Settings ►   [action: settings-toggle] [selected]\n",
		"  Quit   [action: quit]\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

// The account line's names are links (owner direction 2026-10-05): the
// repository to the GitHub dashboard, "Settings…" to the settings page. The
// API part says how pushes to the server go and links nowhere: the app opens
// no server dashboard (owner direction 2026-10-05: out of scope).
func TestAccountLinks(t *testing.T) {
	span := func(text string, l Link) string { return string([]rune(text)[l.From:l.To]) }
	both := ok()
	both.GitHub, both.GitHubLogin, both.PagesURL = "7-of-9/tokenmaxr-usage", "7-of-9", "https://7-of-9.github.io/tokenmaxr-usage/"
	githubOnly := both
	githubOnly.Enrolled = false
	signedOut := ok()
	for _, c := range []struct {
		name  string
		in    Input
		text  string
		links []string // "span → action"
	}{
		{"both", both, "GitHub 7-of-9 → tokenmaxr-usage · API d0m1.com: sent 12s ago", []string{"tokenmaxr-usage dashboard"}},
		{"github only", githubOnly, "GitHub 7-of-9 → tokenmaxr-usage", []string{"tokenmaxr-usage dashboard"}},
		{"not signed in", signedOut, "GitHub: not signed in · Settings… · API d0m1.com: sent 12s ago", []string{"Settings… settings"}},
	} {
		v := Evaluate(c.in)
		var line PanelLine
		for _, l := range Panel(v) {
			if l.Text == c.text {
				line = l
			}
		}
		if line.Text == "" {
			t.Fatalf("%s: no account line %q in\n%s", c.name, c.text, SheetText(Panel(v), "  "))
		}
		var got []string
		for _, l := range line.Links {
			if l.Action != ActNone {
				got = append(got, span(line.Text, l)+" "+l.Action.String())
			}
		}
		if strings.Join(got, ", ") != strings.Join(c.links, ", ") {
			t.Errorf("%s: links %q, want %q", c.name, got, c.links)
		}
	}

	// A click maps x to the column: on a link it runs the link, elsewhere the row's action.
	lines := []PanelLine{{Text: Evaluate(both).Account, Kind: LineDim, Links: accountLinks(Evaluate(both))},
		{Text: "Quit", Kind: LineAction, Action: ActQuit}}
	m := Metrics{Pad: 12, LineH: 20, RuleH: 9, ActionH: 28, CharW: 7.5}
	col := func(c int) int { return 12 + int(float64(c)*7.5) + 1 }
	repo, host := runeIndex(lines[0].Text, "tokenmaxr-usage"), runeIndex(lines[0].Text, "d0m1.com")
	for _, c := range []struct {
		x, y int
		want Action
	}{
		{col(repo), 15, ActDashboard},
		{col(repo + 14), 15, ActDashboard}, // its last rune
		{col(repo + 15), 15, ActNone},      // the space after it
		{col(host), 15, ActNone},           // the API host: status, not a link
		{col(0), 15, ActNone},              // "GitHub", not a link
		{5, 15, ActNone},                   // the padding
		{col(repo), 40, ActQuit},           // the Quit row below
	} {
		if got := m.ClickAt(lines, c.x, c.y); got != c.want {
			t.Errorf("ClickAt(%d, %d) = %s, want %s", c.x, c.y, got, c.want)
		}
	}
	if got := (Metrics{Pad: 12, LineH: 20}).LinkAt(lines, col(repo), 15); got != ActNone {
		t.Errorf("no CharW, yet a link: %s", got)
	}
}
