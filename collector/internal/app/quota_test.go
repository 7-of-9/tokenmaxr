package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/accountusage"
	"github.com/7-of-9/tokenmaxr/collector/internal/logx"
	"github.com/7-of-9/tokenmaxr/collector/internal/model"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/recent"
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
)

func TestRefreshQuotasCadenceAndToggles(t *testing.T) {
	now := time.Date(2026, 10, 4, 6, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	calls := map[string]int{}
	a := &App{Home: t.TempDir(), Log: logx.Discard(), Now: func() time.Time { return now },
		RefreshQuota: func(_ context.Context, provider string) error {
			mu.Lock()
			calls[provider]++
			mu.Unlock()
			if provider == model.ProviderXAI {
				return errors.New("Grok quota read timed out") // failures never stop the tick
			}
			return nil
		}}
	cfg := store.DefaultConfig()
	st := &store.State{}
	deadline := func() time.Time { return now.Add(time.Minute) }

	a.refreshQuotas(context.Background(), &cfg, st, deadline())
	for _, p := range []string{model.ProviderAnthropic, model.ProviderOpenAI, model.ProviderXAI} {
		if calls[p] != 1 {
			t.Fatalf("first round: %s called %d times", p, calls[p])
		}
	}

	now = now.Add(quotaRefreshEvery - time.Second)
	a.refreshQuotas(context.Background(), &cfg, st, deadline())
	if calls[model.ProviderAnthropic] != 1 {
		t.Fatal("refreshed again before quotaRefreshEvery")
	}

	now = now.Add(time.Second)
	a.refreshQuotas(context.Background(), &cfg, st, deadline())
	if calls[model.ProviderAnthropic] != 2 || calls[model.ProviderXAI] != 2 {
		t.Fatalf("not refreshed after quotaRefreshEvery (or a failure blocked a retry): %v", calls)
	}

	// A disabled source is never refreshed.
	cfg.Sources = map[string]bool{model.SourceCodex: false}
	now = now.Add(quotaRefreshEvery)
	a.refreshQuotas(context.Background(), &cfg, st, deadline())
	if calls[model.ProviderOpenAI] != 2 {
		t.Fatalf("a disabled source was refreshed: %v", calls)
	}

	// Too little time left in the tick: skipped without stamping.
	now = now.Add(quotaRefreshEvery)
	before := st.QuotaRefreshed[model.ProviderAnthropic]
	a.refreshQuotas(context.Background(), &cfg, st, now.Add(10*time.Second))
	if !st.QuotaRefreshed[model.ProviderAnthropic].Equal(before) {
		t.Fatal("a short tick stamped a refresh it did not run")
	}

	// The reading of the owner's Chrome: once at first (it retires the old
	// profiles' readings), then never while no link to Chrome is open; with
	// one, every minute.
	base := calls[claudeSite]
	if base == 0 {
		t.Fatalf("the first rounds did not read Chrome: %v", calls)
	}
	retired, _ := json.Marshal(accountusage.MainChrome{Retired: now})
	os.MkdirAll(filepath.Dir(paths.MainChrome(a.Home)), 0o700)
	os.WriteFile(paths.MainChrome(a.Home), retired, 0o600)
	now = now.Add(claudeSiteEvery)
	a.refreshQuotas(context.Background(), &cfg, st, deadline())
	if calls[claudeSite] != base {
		t.Fatalf("Chrome read with no link to it: %v", calls)
	}
	link, _ := json.Marshal(accountusage.ChromeLink{Pid: os.Getpid(), State: accountusage.LinkOpen, Port: 1, Key: "k"})
	os.WriteFile(paths.ChromeLink(a.Home), link, 0o600)
	for i, wait := range []time.Duration{0, claudeSiteEvery - time.Second, time.Second} {
		now = now.Add(wait)
		a.refreshQuotas(context.Background(), &cfg, st, deadline())
		if want := base + []int{1, 1, 2}[i]; calls[claudeSite] != want {
			t.Fatalf("Chrome round, +%s: %d calls, want %d", wait, calls[claudeSite], want)
		}
	}

	// No refresher (tests, nil): nothing runs.
	a.RefreshQuota = nil
	a.refreshQuotas(context.Background(), &cfg, st, deadline())
}

// While Claude Code is in use here, it is asked every tick; once it has been
// idle for claudeInUseFor, or after a failed reading, every quotaRefreshEvery.
func TestClaudeRefreshWhileInUse(t *testing.T) {
	now := time.Date(2026, 12, 6, 4, 0, 0, 0, time.UTC)
	calls := map[string]int{}
	fail := false
	var mu sync.Mutex
	a := &App{Home: t.TempDir(), Log: logx.Discard(), Now: func() time.Time { return now },
		RefreshQuota: func(_ context.Context, provider string) error {
			mu.Lock()
			defer mu.Unlock()
			calls[provider]++
			if fail && provider == model.ProviderAnthropic {
				return errors.New("Claude quota read timed out")
			}
			return nil
		}}
	cfg := store.DefaultConfig()
	st := &store.State{}
	st.RecentWindow().Providers[model.ProviderAnthropic] = &recent.Provider{LastTS: now.Add(-2 * time.Minute)}
	tick := func(d time.Duration) {
		now = now.Add(d)
		a.refreshQuotas(context.Background(), &cfg, st, now.Add(time.Minute))
	}
	tick(0)
	tick(61 * time.Second)
	if calls[model.ProviderAnthropic] != 2 || calls[model.ProviderOpenAI] != 1 {
		t.Fatalf("in use, a minute later: %v", calls)
	}
	// A failed reading: back to every five minutes until one succeeds.
	fail = true
	tick(61 * time.Second)
	tick(61 * time.Second)
	if calls[model.ProviderAnthropic] != 3 {
		t.Fatalf("asked again a minute after a failure: %v", calls)
	}
	fail = false
	st.Recent[model.ProviderAnthropic].LastTS = now.Add(quotaRefreshEvery - time.Minute) // still in use
	tick(quotaRefreshEvery)
	tick(61 * time.Second)
	if calls[model.ProviderAnthropic] != 5 || st.QuotaFailed[model.ProviderAnthropic] != (time.Time{}) {
		t.Fatalf("not every minute again after a success: %v %v", calls, st.QuotaFailed)
	}
	// Idle for ten minutes: every five minutes.
	st.Recent[model.ProviderAnthropic].LastTS = now.Add(-claudeInUseFor)
	tick(61 * time.Second)
	if calls[model.ProviderAnthropic] != 5 {
		t.Fatalf("idle, asked a minute later: %v", calls)
	}
}
