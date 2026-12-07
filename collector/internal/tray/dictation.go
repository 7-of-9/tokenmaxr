package tray

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// The dictations section (owner direction 2026-12-07: "make the GUI
// actually show me how many voice transcripts it's uploaded into Azure
// Storage ... I want to see them working"): after the accounts, one line per
// machine of the fleet: how many of its dictations are in the voice
// project's storage, how many are still to go, and when the last one went
// up. Counts only: no word of a dictation reaches the app.

// DictationMachine is one machine's dictation upload as last reported.
type DictationMachine struct {
	Label string
	// Here is this machine (its figures are its own, not the server's).
	Here bool
	// State is the report's state word (SPEC "Dictations"): "no-settings",
	// "source" (the voice project's own machine), "off", "no-archive", "sending", "up-to-date", "battery", "denied",
	// "failed".
	State    string
	Uploaded int
	Waiting  int
	TooLarge int
	// LastSentAt is when the last dictation went up, ReportedAt when the
	// machine last said how it stands (zero: unknown).
	LastSentAt time.Time
	ReportedAt time.Time
}

// DictationLine is a machine's line as the section shows it.
type DictationLine struct {
	Machine string
	Says    string
	// Count is the "N uploaded" part of Says, drawn in the accent.
	Count string
	Tone  Tone
}

// DictationHeading heads the section.
const DictationHeading = "Dictations"

// dictationStale is how old a report may be before the line says when the
// machine was last heard from (a running machine reports at least every
// half hour).
const dictationStale = 90 * time.Minute

// dictationLines are the machines' lines: those that send first, by label.
func dictationLines(ms []DictationMachine, now time.Time) []DictationLine {
	ms = slices.Clone(ms)
	rank := func(m DictationMachine) int {
		switch m.State {
		case "source", "off", "no-archive", "no-settings":
			return 1
		}
		return 0
	}
	slices.SortStableFunc(ms, func(a, b DictationMachine) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
	})
	out := make([]DictationLine, 0, len(ms))
	for _, m := range ms {
		name := clip(strings.TrimSpace(m.Label), webNameMax)
		if m.Here {
			name += " (here)"
		}
		l := DictationLine{Machine: name}
		var parts []string
		count := func() {
			l.Count = Count(m.Uploaded) + " uploaded"
			parts = append(parts, l.Count)
		}
		switch m.State {
		case "no-settings":
			parts = append(parts, "waiting for the upload settings")
		case "source":
			parts = append(parts, "sends none: the voice project reads its dictations here")
		case "off":
			if m.Uploaded > 0 {
				count()
			}
			parts = append(parts, "sends none (switched off here)")
		case "no-archive":
			parts = append(parts, "no dictation app here")
		default:
			count()
			switch {
			case m.State == "denied":
				parts = append(parts, "the storage refused it, trying again hourly")
				l.Tone = ToneWarn
			case m.Waiting > 0:
				parts = append(parts, Count(m.Waiting)+" to go")
				l.Tone = ToneBusy
			default:
				parts = append(parts, "all sent")
				l.Tone = ToneOK
			}
			switch m.State {
			case "battery":
				parts = append(parts, "paused on battery")
			case "failed":
				parts = append(parts, "the last upload failed, trying again")
				l.Tone = ToneWarn
			}
			if m.TooLarge > 0 {
				parts = append(parts, Count(m.TooLarge)+" too large to send")
			}
			if !m.LastSentAt.IsZero() {
				parts = append(parts, "last "+Ago(m.LastSentAt, now))
			}
		}
		if !m.Here && !m.ReportedAt.IsZero() && now.Sub(m.ReportedAt) > dictationStale {
			parts = append(parts, "heard from "+Ago(m.ReportedAt, now))
		}
		l.Says = strings.Join(parts, " · ")
		out = append(out, l)
	}
	return out
}

// DictationRows are the section: a rule, its heading with the fleet's
// total in the storage, and a line per machine. None when no machine has
// reported.
func DictationRows(lines []DictationLine, total int) []PanelLine {
	if len(lines) == 0 {
		return nil
	}
	heading := PanelLine{Text: DictationHeading, Kind: LineText}
	if total > 0 {
		sum := Count(total) + " in the voice project's storage"
		heading.Text += " · " + sum
		at := utf8.RuneCountInString(DictationHeading + " · ")
		heading.Hi, heading.HiEnd = at, at+utf8.RuneCountInString(Count(total))
	}
	cells := make([][]string, len(lines))
	for i, l := range lines {
		cells[i] = []string{l.Machine, l.Says}
	}
	text := Align(cells, []Col{{}, {Gap: "   "}})
	out := []PanelLine{{Kind: LineRule}, heading}
	for i, l := range lines {
		row := strings.TrimRight(settingsIndent+text[i], " ")
		pl := PanelLine{Text: row, Kind: LineText, Tone: l.Tone}
		if l.Count != "" {
			if at := runeIndex(row, l.Count); at >= 0 {
				pl.Hi, pl.HiEnd = at, at+utf8.RuneCountInString(l.Count)
			}
		}
		out = append(out, pl)
	}
	return out
}
