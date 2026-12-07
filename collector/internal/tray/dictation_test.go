package tray

import (
	"strings"
	"testing"
	"time"
)

func TestDictationSection(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	ms := []DictationMachine{
		{Label: "TOWER", State: "source", ReportedAt: now.Add(-time.Minute)},
		{Label: "STUDIO", Here: true, State: "sending", Uploaded: 1234, Waiting: 56, LastSentAt: now.Add(-2 * time.Minute)},
		{Label: "MINI", State: "up-to-date", Uploaded: 40, TooLarge: 1, LastSentAt: now.Add(-3 * time.Hour), ReportedAt: now.Add(-3 * time.Hour)},
		{Label: "LAPTOP", State: "no-settings", ReportedAt: now.Add(-5 * time.Minute)},
		{Label: "DESK", State: "denied", Uploaded: 9, ReportedAt: now},
	}
	lines := dictationLines(ms, now)
	got := []string{}
	for _, l := range lines {
		got = append(got, l.Machine+": "+l.Says)
	}
	want := []string{
		"DESK: 9 uploaded · the storage refused it, trying again hourly",
		"MINI: 40 uploaded · all sent · 1 too large to send · last 3 h ago · heard from 3 h ago",
		"STUDIO (here): 1,234 uploaded · 56 to go · last 2 min ago",
		"LAPTOP: waiting for the upload settings",
		"TOWER: sends none: the voice project reads its dictations here",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("lines:\n%s", strings.Join(got, "\n"))
	}
	if lines[0].Tone != ToneWarn || lines[1].Tone != ToneOK || lines[2].Tone != ToneBusy {
		t.Fatalf("tones %v %v %v", lines[0].Tone, lines[1].Tone, lines[2].Tone)
	}

	rows := DictationRows(lines, 1283)
	if len(rows) != 2+len(lines) || rows[0].Kind != LineRule || rows[1].Text != "Dictations · 1,283 in the voice project's storage" {
		t.Fatalf("rows %+v", rows[:2])
	}
	if h := []rune(rows[1].Text); string(h[rows[1].Hi:rows[1].HiEnd]) != "1,283" {
		t.Fatalf("heading accent %q", string(h[rows[1].Hi:rows[1].HiEnd]))
	}
	r := []rune(rows[4].Text)
	if !strings.HasPrefix(rows[4].Text, "  STUDIO (here)") || string(r[rows[4].Hi:rows[4].HiEnd]) != "1,234 uploaded" {
		t.Fatalf("row %q accent %q", rows[4].Text, string(r[rows[4].Hi:rows[4].HiEnd]))
	}
	// The states line up in one column.
	col := strings.Index(rows[2].Text, "9 uploaded")
	if col < 0 || strings.Index(rows[4].Text, "1,234") != col {
		t.Fatalf("columns:\n%s\n%s", rows[2].Text, rows[4].Text)
	}
	if DictationRows(nil, 0) != nil {
		t.Fatal("a section with no machine")
	}
	// The window shows it, after the accounts and before the actions.
	v := View{Machine: "STUDIO", Dictations: lines, DictationTotal: 1283}
	w := Window(v)
	at := -1
	for i, l := range w {
		if strings.HasPrefix(l.Text, DictationHeading) {
			at = i
		}
	}
	if at < 0 || w[len(w)-1].Text != "Quit" && w[len(w)-2].Text != "Quit" {
		t.Fatalf("window rows: %+v", w)
	}
}
