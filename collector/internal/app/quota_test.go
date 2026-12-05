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

	// The Claude website reading: never before a Claude browser profile is
	// set up; then the round looks every minute for a profile that is due
	// (each keeps its own hourly turn, accountusage.RefreshClaudeWebAll).
	if calls[claudeSite] != 0 {
		t.Fatalf("the website was read without a sign-in: %v", calls)
	}
	profile := filepath.Join(paths.Browser(a.Home), "claude")
	os.MkdirAll(profile, 0o700)
	os.WriteFile(filepath.Join(profile, "tokenmaxr-browser.txt"), []byte("browser"), 0o600)
	for i, wait := range []time.Duration{0, claudeSiteEvery - time.Second, time.Second} {
		now = now.Add(wait)
		a.refreshQuotas(context.Background(), &cfg, st, deadline())
		if want := []int{1, 1, 2}[i]; calls[claudeSite] != want {
			t.Fatalf("website round, +%s: %d calls, want %d", wait, calls[claudeSite], want)
		}
	}
	// A sign-in window closed since the profile's last reading: the next
	// round reads it, however soon after the last one it comes; once it has
	// been read, the minute holds again.
	signIn, _ := json.Marshal(accountusage.ClaudeReader{SignInAt: now.Add(-time.Minute), AttemptAt: now.Add(-time.Hour)})
	os.WriteFile(filepath.Join(profile, "tokenmaxr-reader.json"), signIn, 0o600)
	now = now.Add(time.Second)
	a.refreshQuotas(context.Background(), &cfg, st, deadline())
	if calls[claudeSite] != 3 {
		t.Fatalf("a closed sign-in window waited for the minute: %d calls", calls[claudeSite])
	}
	read, _ := json.Marshal(accountusage.ClaudeReader{SignInAt: now.Add(-time.Minute), AttemptAt: now})
	os.WriteFile(filepath.Join(profile, "tokenmaxr-reader.json"), read, 0o600)
	now = now.Add(time.Second)
	a.refreshQuotas(context.Background(), &cfg, st, deadline())
	if calls[claudeSite] != 3 {
		t.Fatalf("read again within the minute: %d calls", calls[claudeSite])
	}

	// No refresher (tests, nil): nothing runs.
	a.RefreshQuota = nil
	a.refreshQuotas(context.Background(), &cfg, st, deadline())
}
