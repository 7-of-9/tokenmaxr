package tray

// The styled sheet (owner direction 2026-12-04: "make it present in the same
// look & feel as the website; fonts, nav header; stop its width jumping
// around"): what the Windows renderer draws from a sheet's rows. The
// heading becomes a navigation bar across the top, as the website's: the
// icon, "tokenmaxr / MACHINE" and, at its right, the rows that open
// something else (the dashboard, the log) as buttons. The provider rows
// become a table with one row of column labels above them, drawn at fixed
// positions in a sheet of fixed width (Metrics.Nav, StyledCols), so
// nothing moves when a figure grows. The rows themselves are the model's:
// hit-testing is still Metrics over Styled's rows.

// Pill is a button of the navigation bar.
type Pill struct {
	Text   string
	Action Action
}

// StyledCols is the styled sheet's width in characters of its text font,
// inside the padding. The provider table's columns are placed in it
// (StyledAgeCol and the right edges below), in characters from the left.
const (
	StyledCols = 88
	// StyledMinCols is the narrowest the main window can be made.
	StyledMinCols = 72
	// StyledAgeCol is where the age column starts; the +latest, 24 h and
	// 30 d columns end at the next three.
	StyledAgeCol    = 22
	StyledLatestEnd = 50
	StyledDayEnd    = 69
	StyledMonthEnd  = StyledCols
)

// The column labels of the provider table.
var styledHead = [5]string{"", "last event", "", "24h", "30d"}

// pillText names the rows that become buttons.
func pillText(a Action) string {
	switch a {
	case ActDashboard:
		return "dashboard"
	case ActOpenLog:
		return "log"
	}
	return ""
}

// Styled is lines as the styled sheet shows them: its rows, and the
// navigation bar's buttons. Without a heading (nothing to hang a bar on)
// the rows are lines' own.
func Styled(lines []PanelLine) (rows []PanelLine, pills []Pill) {
	if len(lines) == 0 || !lines[0].Header {
		return lines, nil
	}
	first := -1
	for i, l := range lines {
		if l.Row == RowProvider {
			first = i
			break
		}
	}
	rows = make([]PanelLine, 0, len(lines)+1)
	for i, l := range lines {
		if t := pillText(l.Action); t != "" && l.Kind == LineAction {
			pills = append(pills, Pill{Text: t, Action: l.Action})
			continue
		}
		// The labels go above the rule that opens the provider table.
		if first > 0 && i == first-1 && l.Kind == LineRule {
			rows = append(rows, PanelLine{Kind: LineDim, Row: RowHead, Cells: styledHead})
		}
		rows = append(rows, l)
	}
	return rows, pills
}
