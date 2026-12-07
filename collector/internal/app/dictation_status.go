package app

// How the dictation upload stands, in the app (owner direction 2026-12-07:
// "make the GUI actually show me how many voice transcripts it's uploaded
// into Azure Storage ... I want to see them working"). Each machine reports
// its counts to the server it uploads to (PUT /api/fleet/dictation/status:
// counts, a state word and the time of the last upload, never a word of a
// dictation) after each tick when they changed, and at least every half
// hour; the app reads every machine's (GET) at most once a minute after a
// tick, keeps them in memory only, and lists them in its window under the
// accounts (tray.DictationRows), this machine's from its own records.

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/dictation"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
	"github.com/7-of-9/tokenmaxr/collector/internal/tray"
	"github.com/7-of-9/tokenmaxr/collector/internal/upload"
)

const (
	// dictationReportEvery is how often an unchanged report is sent again,
	// so the app can tell a machine that runs from one that stopped.
	dictationReportEvery = 30 * time.Minute
	// fleetDictationsEvery is how often the app asks the server again.
	fleetDictationsEvery = time.Minute
)

// dictationStatus is how this machine's dictation upload stands now.
func (a *App) dictationStatus(cfg *store.Config, sec store.Secrets, st *store.State) upload.DictationStatus {
	d := &st.Dictation
	s := upload.DictationStatus{}
	if sent, err := dictation.LoadSent(paths.DictationSent(a.Home)); err == nil {
		s.Uploaded, s.TooLarge = sent.Uploaded(), sent.Skipped()
	}
	if !d.LastSentAt.IsZero() {
		s.LastSentAt = d.LastSentAt.UTC().Format(time.RFC3339)
	}
	srcs := dictation.Present(dictation.Sources())
	if len(srcs) > 0 {
		s.App = srcs[0].App
	}
	switch {
	case sec.Dictation == nil:
		s.State = "no-settings"
	case sec.Dictation.Own:
		// The voice project's own machine: it reads the archive here.
		s.State = "source"
	case cfg.Dictation != nil && cfg.Dictation.Off:
		s.State = "off"
	case len(srcs) == 0:
		s.State = "no-archive"
	case a.Now().Before(d.DeniedUntil):
		s.State = "denied"
	case d.Outcome == "battery":
		s.State = "battery"
	case d.Outcome == "failed":
		s.State = "failed"
	case d.Waiting > 0:
		s.State = "sending"
	default:
		s.State = "up-to-date"
	}
	switch s.State {
	case "no-settings", "source", "off", "no-archive":
	default:
		s.Waiting = d.Waiting
	}
	return s
}

// reportDictation sends this machine's status to the server when it
// changed or is half an hour old. A failure is logged once and tried again
// with the next tick.
func (a *App) reportDictation(ctx context.Context, cfg *store.Config, sec store.Secrets, st *store.State) {
	if !fleetReach(cfg, sec) || st.Unauthorized {
		return
	}
	d := &st.Dictation
	s := a.dictationStatus(cfg, sec, st)
	b, _ := json.Marshal(s)
	now := a.Now()
	if string(b) == d.Reported && now.Sub(d.ReportedAt) < dictationReportEvery && !d.ReportedAt.After(now) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, fleetTimeout)
	err := a.fleetClient(cfg, sec).PutDictationStatus(ctx, s)
	cancel()
	if err != nil {
		msg := err.Error()
		if upload.Code(err) == http.StatusNotFound {
			msg = "the server does not take them yet"
		}
		if msg != d.ReportError {
			d.ReportError = msg
			a.Log.Printf("dictation: the counts could not be reported: %s", msg)
		}
		return
	}
	d.Reported, d.ReportedAt, d.ReportError = string(b), now, ""
}

// fleetDictations are the machines' reports as last read (memory only).
type fleetDictations struct {
	mu     sync.Mutex
	at     time.Time
	rows   []upload.DictationStatus
	failed string
}

// read asks the server for the reports when due and reports whether it
// got them.
func (f *fleetDictations) read(ctx context.Context, a *App) bool {
	cfg, err := store.LoadConfig(a.Home)
	if err != nil {
		return false
	}
	sec, err := store.LoadSecrets(a.Home)
	if err != nil || !serverOn(&cfg, sec) {
		return false
	}
	now := a.Now()
	f.mu.Lock()
	due := f.at.IsZero() || now.Sub(f.at) >= fleetDictationsEvery || now.Before(f.at)
	if due {
		f.at = now
	}
	f.mu.Unlock()
	if !due {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, fleetLimitsTimeout)
	defer cancel()
	got, err := upload.NewClient(cfg.Server(), sec.Token, a.Version).GetDictationStatus(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil {
		msg := err.Error()
		if upload.Code(err) == http.StatusNotFound {
			msg = "the server does not offer them yet"
		}
		if msg != f.failed {
			a.Log.Printf("app: the fleet's dictations: %s", msg)
			f.failed = msg
		}
		return false
	}
	f.rows, f.failed = got, ""
	return true
}

func (f *fleetDictations) all() []upload.DictationStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rows
}

// dictationMachines are the section's machines: every report the server
// holds, this machine's replaced by its own figures (newer than its last
// report). With no report anywhere and no settings here, none: the section
// stays out of the window until dictations are in use.
func (a *App) dictationMachines(cfg *store.Config, sec store.Secrets, st *store.State, rows []upload.DictationStatus) []tray.DictationMachine {
	var out []tray.DictationMachine
	here := false
	for _, r := range rows {
		m := tray.DictationMachine{Label: r.Label, State: r.State, Uploaded: r.Uploaded, Waiting: r.Waiting, TooLarge: r.TooLarge}
		m.LastSentAt, _ = time.Parse(time.RFC3339, r.LastSentAt)
		m.ReportedAt, _ = time.Parse(time.RFC3339, r.UpdatedAt)
		if r.ID != "" && r.ID == sec.MachineID {
			m, here = a.dictationHere(cfg, sec, st, r.Label), true
		}
		out = append(out, m)
	}
	if !here && (len(out) > 0 || sec.Dictation != nil) {
		label := cfg.MachineLabel
		if label == "" {
			label = "this machine"
		}
		out = append(out, a.dictationHere(cfg, sec, st, label))
	}
	return out
}

// dictationHere is this machine's line from its own records.
func (a *App) dictationHere(cfg *store.Config, sec store.Secrets, st *store.State, label string) tray.DictationMachine {
	s := a.dictationStatus(cfg, sec, st)
	m := tray.DictationMachine{Label: label, Here: true, State: s.State, Uploaded: s.Uploaded, Waiting: s.Waiting, TooLarge: s.TooLarge,
		LastSentAt: st.Dictation.LastSentAt}
	return m
}
