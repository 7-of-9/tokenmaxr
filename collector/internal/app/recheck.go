package app

// The weekly re-check (SPEC "Weekly re-check"). Once a week every log is
// read again from the start, for lines the cursors missed and for events
// that changed since they were queued (a better account attribution, a
// model learnt later). Until 0.4.48 it queued all history again, about
// 150,000 events on the owner's PC, which the app showed as "Uploading 24% ·
// 111,212 left" for a quarter of an hour every week while the server was
// sent what it already had, and new usage waited behind it (owner report
// 2026-12-05). It now queues only what is new or changed: the record of
// what each event was like when it was queued (internal/sentlog) says so.
// The first re-check on a machine has no full record yet: it takes an event
// as sent when the rollup counts it as it is, or when it is dated before
// the last full send began, and writes the record whole when it ends.

import (
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/outbox"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/rollup"
	"github.com/7-of-9/tokenmaxr/collector/internal/sentlog"
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
)

// recheckMargin is how long before the last full send began an event may be
// dated and still have been written after it (a message is dated when it
// starts and written when it ends).
const recheckMargin = 2 * time.Hour

// recheck is a re-check under way, for one tick.
type recheck struct {
	// sent is the record as loaded, with what this tick queued.
	sent sentlog.Set
	// seed: the record is not whole yet (the first re-check), so an event
	// it lacks is taken as sent when the rollup counts it as it is (ru), or
	// when it is dated before before.
	seed   bool
	ru     *rollup.Rollup
	before time.Time
	// read and skipped count this tick's events.
	read, skipped int
}

func (a *App) startRecheck(st *store.State, ru *rollup.Rollup) *recheck {
	rc := &recheck{ru: ru, before: st.RecheckBefore, seed: !st.SentLog}
	s, err := sentlog.Load(paths.Sent(a.Home))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			a.Log.Printf("sent: %v; re-checking without it", err)
		}
		s, rc.seed = sentlog.Set{}, true
	}
	rc.sent = s
	return rc
}

// endRecheck ends the re-check once its scan is complete: the record is
// written back whole (one record per event) and from now on is the full one.
func (a *App) endRecheck(st *store.State, rc *recheck) {
	if err := sentlog.Write(paths.Sent(a.Home), rc.sent); err != nil {
		a.Log.Printf("sent: %v", err)
		st.EndRecheck()
		return
	}
	a.Log.Printf("scan: weekly re-check done: %d events on record", len(rc.sent))
	st.EndRecheck()
	st.SentLog = true
}

// forgetSent drops the record of what was queued: another server has none
// of it.
func (a *App) forgetSent(st *store.State) {
	if err := os.Remove(paths.Sent(a.Home)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		a.Log.Printf("sent: %v", err)
	}
	st.SentLog = false
	st.EndRecheck()
}

// filter is what of out goes to the server, and the records of what goes
// (and, while the record is not whole, of every event read). Outside a
// re-check everything goes.
func (rc *recheck) filter(out outbox.Batch) (outbox.Batch, []sentlog.Rec) {
	send := outbox.Batch{Limits: out.Limits, AccountUsage: out.AccountUsage, Attempts: out.Attempts}
	recs := make([]sentlog.Rec, 0, len(out.Usage)+len(out.Activity)+len(out.Prompts))
	keep := func(id string, v any, ts time.Time, counted func(*rollup.Rollup) bool) bool {
		r, ok := sentlog.Of(id, v)
		if !ok {
			return true
		}
		if rc == nil {
			recs = append(recs, r)
			return true
		}
		rc.read++
		switch {
		case rc.sent.Has(r):
			rc.skipped++
			return false
		case rc.seed && (ts.Before(rc.before) || rc.ru != nil && counted(rc.ru)):
			rc.skipped++
			recs = append(recs, r)
			return false
		}
		recs = append(recs, r)
		return true
	}
	for _, e := range out.Usage {
		if keep(e.ID, e, e.TS, func(ru *rollup.Rollup) bool { return ru.HasUsage(e) }) {
			send.Usage = append(send.Usage, e)
		}
	}
	for _, e := range out.Activity {
		if keep(e.ID, e, e.TS, func(ru *rollup.Rollup) bool { return ru.HasActivity(e) }) {
			send.Activity = append(send.Activity, e)
		}
	}
	for _, p := range out.Prompts {
		if keep(p.ID, p, p.TS, func(ru *rollup.Rollup) bool { return ru.HasPrompt(p) }) {
			send.Prompts = append(send.Prompts, p)
		}
	}
	return send, recs
}

// queued adds what this tick queued to the record in hand.
func (rc *recheck) queued(recs []sentlog.Rec) {
	if rc == nil {
		return
	}
	for _, r := range recs {
		rc.sent[r.Key] = r.Print
	}
}
