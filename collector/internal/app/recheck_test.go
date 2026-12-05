package app

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/sentlog"
	"github.com/7-of-9/tokenmaxr/collector/internal/sources"
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
)

// The weekly re-check reads all history again but queues only what is new or
// changed since it was queued (owner report 2026-12-05: "stuck at uploading
// 24%, 111,000 left").
func TestWeeklyRecheckQueuesOnlyWhatChanged(t *testing.T) {
	api, srv := newFakeAPI(t)
	a, logPath, out := newTestApp(t)
	// A log's lines keep their dates when read again.
	a.Sources = func() []sources.Source { return []sources.Source{&synthSource{path: logPath, at: time.Now().Add(-time.Hour).Truncate(time.Second)}} }
	ctx := context.Background()
	if err := a.Install(ctx, InstallOptions{Join: "D0M1-r", Endpoint: srv.URL, Label: "box", Yes: true, NoAutostart: true}); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	rep, err := a.Tick(ctx, TickOptions{})
	if err != nil || rep.Queued != 7 {
		t.Fatalf("first tick: queued %d, %v", rep.Queued, err)
	}
	weekOn := func() {
		t.Helper()
		st, _ := store.LoadState(a.Home)
		st.LastFullReparse = time.Now().Add(-8 * 24 * time.Hour)
		if err := store.SaveState(a.Home, st); err != nil {
			t.Fatal(err)
		}
	}
	recheck := func(want int) {
		t.Helper()
		weekOn()
		rep, err := a.Tick(ctx, TickOptions{})
		if err != nil || rep.Queued != want {
			t.Fatalf("re-check queued %d, want %d (%v)", rep.Queued, want, err)
		}
		st, _ := store.LoadState(a.Home)
		if st.Recheck || !st.SentLog || !st.LastFullReparse.After(time.Now().Add(-time.Hour)) {
			t.Fatalf("after the re-check: recheck %v, sentLog %v, last %v", st.Recheck, st.SentLog, st.LastFullReparse)
		}
	}

	// The first re-check: no full record yet, but every event was queued
	// since this version was installed, so none goes again.
	recheck(0)
	sent, err := sentlog.Load(paths.Sent(a.Home))
	if err != nil || len(sent) != 6 {
		t.Fatalf("record: %d, %v", len(sent), err)
	}
	// What the server holds is what the record says was queued.
	for _, e := range api.usage {
		if r, _ := sentlog.Of(e.ID, e); !sent.Has(r) {
			t.Fatalf("usage %s is not on record as the server has it", e.ID)
		}
	}

	// New lines go as before.
	f, _ := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("line-3\n")
	f.Close()
	if rep, _ = a.Tick(ctx, TickOptions{}); rep.Queued != 3 {
		t.Fatalf("new line queued %d", rep.Queued)
	}
	recheck(0)

	// An event that changed since it was queued (here: its record says
	// otherwise) goes again, and only it.
	var changed sentlog.Rec
	for _, e := range api.usage {
		changed, _ = sentlog.Of(e.ID, e)
		break
	}
	changed.Print++
	if err := sentlog.Append(paths.Sent(a.Home), []sentlog.Rec{changed}); err != nil {
		t.Fatal(err)
	}
	recheck(1)
	recheck(0)

	// Without the record (lost), the re-check sends everything.
	os.Remove(paths.Sent(a.Home))
	recheck(9)
	recheck(0)
}
