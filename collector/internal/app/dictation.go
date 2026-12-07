package app

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/dictation"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
)

// The owner's dictations, sent to his voice project (SPEC "Dictations";
// internal/dictation). The voice project drops the upload settings (its
// storage, a create-only SAS and its public key) in a file on its own
// machine; that machine's collector takes them, shares them with the fleet
// through the server sealed with the fleet key, and sends none itself (the
// voice project reads its archive there directly). Every other machine adopts
// them and sends its dictations, sealed to the voice project's key, a little
// each tick. Nothing of a dictation but counts, sizes and its date-time stem
// is logged.
const (
	// dictationPassMax bounds one tick's sending, and dictationPassEvery
	// spaces the passes: the tick holds the lock the settings page and the
	// app's own saves wait for, so a backfill takes a few seconds of each
	// minute, never most of it. dictationRate is its pace (owner's voice
	// project, 2026-12-07: at most 1 MB/s).
	dictationPassMax   = 10 * time.Second
	dictationPassEvery = 50 * time.Second
	dictationRate      = 1 << 20
	// dictationDeniedWait is how long a refused upload (403) waits.
	dictationDeniedWait = time.Hour
	// dictationLogEvery spaces the backfill's progress lines.
	dictationLogEvery = 10 * time.Minute
	// dictationWaitPoll is how often a machine without the settings looks
	// for them (owner direction 2026-12-07, through the voice project: "Why
	// can't it upload it immediately?"); one that has them looks hourly
	// (fleetPollEvery) for a renewal or a withdrawal.
	dictationWaitPoll = 2 * time.Minute
)

func dictationSettings(d *store.DictationSecrets) dictation.Settings {
	return dictation.Settings{StorageAccount: d.StorageAccount, Container: d.Container, SAS: d.SAS, RecipientPub: d.RecipientPub}
}

func dictationSecrets(s dictation.Settings, own bool) *store.DictationSecrets {
	return &store.DictationSecrets{StorageAccount: s.StorageAccount, Container: s.Container, SAS: s.SAS, RecipientPub: s.RecipientPub, Own: own}
}

// fleetDictation runs this tick's part of the dictation settings: taking a
// dropped file, sharing this machine's own settings when they changed or a
// day has passed, or following the fleet's share (adopting, renewing, or
// dropping it once withdrawn). The caller holds the lock.
func (a *App) fleetDictation(ctx context.Context, cfg *store.Config, sec *store.Secrets, st *store.State) {
	a.takeDictationDrop(ctx, cfg, sec, st)
	if !fleetReach(cfg, *sec) || st.Unauthorized {
		return
	}
	d := &st.Dictation
	now := a.Now()
	retry := d.LastError == "" || now.Sub(d.Polled) >= fleetRetryEvery
	every := fleetPollEvery
	if sec.Dictation == nil {
		every = dictationWaitPoll
	}
	switch {
	case sec.Dictation != nil && sec.Dictation.Own:
		s := dictationSettings(sec.Dictation)
		if retry && (d.Shared != dictation.Fingerprint(sec.Key(), s) || now.Sub(d.SharedAt) >= fleetReshareEvery) {
			a.shareDictation(ctx, cfg, *sec, st)
		}
	case now.Sub(d.Polled) >= every || d.Polled.After(now) || d.LastError != "" && retry:
		a.adoptDictation(ctx, cfg, sec, st)
	}
}

// takeDictationDrop takes the settings file dropped on this machine: kept
// in secrets.json as this machine's own (shared with the fleet next), this
// machine marked as one that sends none, and the file deleted. A file with
// no settings withdraws them. A file that is not valid stays, and why is
// logged once (never the SAS).
func (a *App) takeDictationDrop(ctx context.Context, cfg *store.Config, sec *store.Secrets, st *store.State) {
	path := paths.DictationDrop(a.Home)
	s, withdraw, err := dictation.ReadDrop(path)
	if errors.Is(err, os.ErrNotExist) {
		st.Dictation.DropError = ""
		return
	}
	if err != nil {
		if msg := err.Error(); msg != st.Dictation.DropError {
			st.Dictation.DropError = msg
			a.Log.Printf("dictation: the dropped settings file was not taken: %s", msg)
		}
		return
	}
	st.Dictation.DropError = ""
	if withdraw {
		was := sec.Dictation
		sec.Dictation = nil
		if err := store.SaveSecrets(a.Home, *sec); err != nil {
			sec.Dictation = was
			a.Log.Printf("dictation: %v", err)
			return
		}
		os.Remove(path)
		if fleetReach(cfg, *sec) {
			wctx, cancel := context.WithTimeout(ctx, fleetTimeout)
			err := a.fleetClient(cfg, *sec).DeleteFleetDictation(wctx)
			cancel()
			if err != nil {
				st.Dictation.LastError = "withdrawing the dictation settings: " + err.Error()
			}
		}
		st.Dictation.Shared, st.Dictation.SharedAt = "", time.Time{}
		a.Log.Printf("dictation: upload settings withdrawn from the fleet")
		return
	}
	if cfg.Dictation == nil {
		cfg.Dictation = &store.DictationConfig{}
	}
	was, wasOff := sec.Dictation, cfg.Dictation.Off
	sec.Dictation, cfg.Dictation.Off = dictationSecrets(s, true), true
	if err := store.SaveSecrets(a.Home, *sec); err != nil {
		sec.Dictation, cfg.Dictation.Off = was, wasOff
		a.Log.Printf("dictation: %v", err)
		return
	}
	if err := store.SaveConfig(a.Home, *cfg); err != nil {
		a.Log.Printf("dictation: %v", err)
	}
	os.Remove(path)
	st.Dictation.Shared = ""
	a.Log.Printf("dictation: upload settings taken from the dropped file; this machine sends none itself and shares them with the fleet")
}

// shareDictation seals this machine's own settings with the fleet key and
// puts them on the server.
func (a *App) shareDictation(ctx context.Context, cfg *store.Config, sec store.Secrets, st *store.State) {
	d := &st.Dictation
	d.Polled = a.Now()
	s := dictationSettings(sec.Dictation)
	blob, err := dictation.SealShare(sec.Key(), s)
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, fleetTimeout)
		_, err = a.fleetClient(cfg, sec).PutFleetDictation(ctx, blob)
		cancel()
	}
	if err != nil {
		d.LastError = "sharing the dictation settings: " + err.Error()
		a.Log.Printf("dictation: %s", d.LastError)
		return
	}
	first := d.Shared == ""
	d.Shared, d.SharedAt, d.LastError = dictation.Fingerprint(sec.Key(), s), d.Polled, ""
	if first {
		a.Log.Printf("dictation: upload settings shared with the fleet through %s (sealed with the fleet key)", cfg.Endpoint)
	}
}

// adoptDictation follows the fleet's share: adopted or renewed when it
// changed, dropped when it is withdrawn.
func (a *App) adoptDictation(ctx context.Context, cfg *store.Config, sec *store.Secrets, st *store.State) {
	d := &st.Dictation
	d.Polled = a.Now()
	ctx, cancel := context.WithTimeout(ctx, fleetTimeout)
	defer cancel()
	cur, err := a.fleetClient(cfg, *sec).GetFleetDictation(ctx)
	if err != nil {
		d.LastError = "looking for the fleet's dictation settings: " + err.Error()
		return
	}
	d.LastError = ""
	if cur == nil {
		if sec.Dictation != nil {
			was := sec.Dictation
			sec.Dictation = nil
			if err := store.SaveSecrets(a.Home, *sec); err != nil {
				sec.Dictation = was
				a.Log.Printf("dictation: %v", err)
				return
			}
			a.Log.Printf("dictation: the fleet's upload settings were withdrawn; this machine sends no more dictations")
		}
		return
	}
	s, err := dictation.OpenShare(sec.Key(), cur.Blob)
	if err != nil {
		d.LastError = err.Error()
		return
	}
	if sec.Dictation != nil && dictationSettings(sec.Dictation) == s {
		return
	}
	first := sec.Dictation == nil
	was := sec.Dictation
	sec.Dictation = dictationSecrets(s, false)
	if err := store.SaveSecrets(a.Home, *sec); err != nil {
		sec.Dictation = was
		a.Log.Printf("dictation: %v", err)
		return
	}
	what := "renewed"
	if first {
		what = "adopted"
	}
	a.Log.Printf("dictation: the fleet's upload settings %s; this machine %s", what, a.dictationRole(cfg))
}

func (a *App) dictationRole(cfg *store.Config) string {
	if cfg.Dictation != nil && cfg.Dictation.Off {
		return "sends none (switched off here)"
	}
	if srcs := dictation.Present(dictation.Sources()); len(srcs) > 0 {
		return "sends its " + srcs[0].App + " dictations, sealed to the voice project's key"
	}
	return "has no dictation archive to send"
}

// dictationPass sends some of this machine's dictations, with what is left
// of the tick's budget (dictationPassMax at most), once a dictationPassEvery.
func (a *App) dictationPass(ctx context.Context, cfg *store.Config, sec store.Secrets, st *store.State, deadline time.Time) {
	if sec.Dictation == nil || cfg.Dictation != nil && cfg.Dictation.Off {
		return
	}
	now := a.Now()
	d := &st.Dictation
	if now.Before(d.DeniedUntil) || now.Sub(d.PassAt) < dictationPassEvery && !d.PassAt.After(now) {
		return
	}
	until := now.Add(dictationPassMax)
	if end := deadline.Add(-3 * time.Second); end.Before(until) {
		until = end
	}
	if until.Sub(now) < 3*time.Second {
		return
	}
	srcs := dictation.Present(dictation.Sources())
	if len(srcs) == 0 {
		return
	}
	sent, err := dictation.LoadSent(paths.DictationSent(a.Home))
	if err != nil {
		a.Log.Printf("dictation: the record of what was sent could not be read")
		return
	}
	machine := ""
	if cfg.Dictation != nil {
		machine = cfg.Dictation.Machine
	}
	p := dictation.Pass{
		Settings:  dictationSettings(sec.Dictation),
		Machine:   dictation.Label(machine),
		Sent:      sent,
		Client:    &http.Client{Timeout: 60 * time.Second},
		Now:       a.Now,
		Until:     until,
		Rate:      dictationRate,
		OnBattery: dictation.OnBattery,
		Sleep: func(ctx context.Context, d time.Duration) {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
			case <-t.C:
			}
		},
		Note: func(stem string, size int64) {
			a.Log.Printf("dictation: %s not sent: %.1f MB, over the %d MB limit", stem, float64(size)/(1<<20), dictation.MaxAudio>>20)
		},
	}
	d.PassAt = now
	pctx, cancel := context.WithDeadline(ctx, until.Add(2*time.Second))
	r := p.Run(pctx, srcs)
	cancel()
	d.Sent += r.Sent
	d.Waiting = r.Left
	if r.Sent > 0 {
		d.LastSentAt = a.Now()
	}
	switch {
	case r.Battery:
		d.Outcome = "battery"
	case r.Failed:
		d.Outcome = "failed"
	default:
		d.Outcome = ""
	}
	switch {
	case r.Denied:
		d.DeniedUntil = now.Add(dictationDeniedWait)
		a.Log.Printf("dictation: the storage refused the upload (its access has expired or was withdrawn): %d sent this pass, %d waiting; trying again in an hour", r.Sent, r.Left)
		d.LoggedAt = now
	case r.Sent > 0 && (r.Left == 0 || now.Sub(d.LoggedAt) >= dictationLogEvery):
		a.Log.Printf("dictation: %d sent (%d in all from here), %d already there, %d waiting", r.Sent, d.Sent, r.There, r.Left)
		d.LoggedAt = now
	case r.Failed && now.Sub(d.LoggedAt) >= dictationLogEvery:
		a.Log.Printf("dictation: an upload failed; %d sent this pass, %d waiting, tried again at the next", r.Sent, r.Left)
		d.LoggedAt = now
	}
}
