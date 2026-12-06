package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/accountusage"
	"github.com/7-of-9/tokenmaxr/collector/internal/model"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
)

// quotaRefreshEvery is how often each provider's installed client is asked
// for a fresh quota meter. The page's "Read … ago" then tracks the provider
// within about this interval (plus limits.ResendAfter).
const quotaRefreshEvery = 5 * time.Minute

// quotaRefreshTimeout bounds one round; clients answer in about 1-2 s.
const quotaRefreshTimeout = 25 * time.Second

// While Claude Code is in use here (an event in the last claudeInUseFor),
// it is asked every tick (claudeRefreshInUse; ticks are a minute apart), so a
// Fable or weekly meter climbing towards its limit shows within a minute or
// two (owner direction 2026-12-06: "query, probe, fable status much more real
// time and granular"). A failed reading falls back to quotaRefreshEvery.
const (
	claudeRefreshInUse = 50 * time.Second
	claudeInUseFor     = 10 * time.Minute
)

// quotaEvery is how often provider's client is due to be asked.
func quotaEvery(provider string, every time.Duration, st *store.State, now time.Time) time.Duration {
	if provider != model.ProviderAnthropic {
		return every
	}
	if failed := st.QuotaFailed[provider]; !failed.IsZero() && now.Sub(failed) < quotaRefreshEvery {
		return every
	}
	if p := st.Recent[provider]; p != nil && !p.LastTS.IsZero() && now.Sub(p.LastTS) < claudeInUseFor {
		return claudeRefreshInUse
	}
	return every
}

// claudeSite is the reading of the Claude website's usage page: the unused
// limit resets each account holds, which Anthropic lists nowhere else
// (accountusage/claude_web*.go). Each of the collector's Claude browser
// profiles keeps its own hourly turn (owner direction 2026-12-03), so the
// round looks every minute for one that is due; it runs only once a
// profile has been set up ("claude-web add").
const (
	claudeSite      = "anthropic-site"
	claudeSiteEvery = time.Minute
)

var quotaProviders = []struct {
	provider, source string
	every            time.Duration
}{
	{model.ProviderAnthropic, model.SourceClaudeCode, quotaRefreshEvery},
	{model.ProviderOpenAI, model.SourceCodex, quotaRefreshEvery},
	{model.ProviderXAI, model.SourceGrokCLI, quotaRefreshEvery},
	{claudeSite, model.SourceClaudeCode, claudeSiteEvery},
}

// errQuotaNotInUse: the client shows no sign of use in this home, so it is
// not started.
var errQuotaNotInUse = errors.New("not in use")

func quietQuotaErr(err error) bool {
	return errors.Is(err, errQuotaNotInUse) || errors.Is(err, accountusage.ErrNoClaude) || errors.Is(err, accountusage.ErrNoWebSignIn) ||
		errors.Is(err, accountusage.ErrNoClaudeUsage) ||
		errors.Is(err, accountusage.ErrNothingDue) ||
		errors.Is(err, accountusage.ErrNoGrok) || errors.Is(err, accountusage.ErrNoClient)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// refreshQuotaWithClient is the production RefreshQuota. A client runs only
// when its own files show it is in use here; nothing is read from them.
func (a *App) refreshQuotaWithClient(ctx context.Context, provider string) error {
	work := paths.QuotaWork(a.Home)
	switch provider {
	case model.ProviderAnthropic:
		if !exists(filepath.Join(a.UserHome, ".claude.json")) {
			return errQuotaNotInUse
		}
		return accountusage.RefreshClaude(ctx, a.UserHome, filepath.Join(work, "claude"), paths.ClaudeQuota(a.Home), a.Now)
	case model.ProviderOpenAI:
		if !exists(filepath.Join(a.CodexHome, "auth.json")) {
			return errQuotaNotInUse
		}
		return accountusage.RefreshCodex(ctx, a.UserHome, a.CodexHome, paths.CodexQuota(a.Home), a.Now())
	case claudeSite:
		return accountusage.RefreshClaudeWebAll(ctx, paths.Browser(a.Home), paths.ClaudeSite(a.Home), a.Now())
	case model.ProviderXAI:
		if !exists(filepath.Join(a.UserHome, ".grok", "logs")) {
			return errQuotaNotInUse
		}
		return accountusage.RefreshGrok(ctx, a.UserHome, filepath.Join(work, "grok"))
	}
	return errQuotaNotInUse
}

// refreshQuotas asks each enabled provider's client for a fresh meter, at
// most every quotaRefreshEvery per provider, in parallel, before the scan
// reads meters. Attempts are recorded in st so headless runs (a process a
// minute) keep the same cadence. Failures never stop collection.
func (a *App) refreshQuotas(ctx context.Context, cfg *store.Config, st *store.State, deadline time.Time) {
	if a.RefreshQuota == nil {
		return
	}
	now := a.Now()
	if deadline.Sub(now) < quotaRefreshTimeout+5*time.Second {
		return
	}
	if st.QuotaRefreshed == nil {
		st.QuotaRefreshed = map[string]time.Time{}
	}
	type due struct{ provider, source string }
	label := func(d due) string {
		if d.provider == claudeSite {
			return "claude website"
		}
		return d.source
	}
	var run []due
	for _, p := range quotaProviders {
		if !cfg.SourceEnabled(p.source) {
			continue
		}
		closed := false
		if p.provider == claudeSite {
			profiles := accountusage.ClaudeProfiles(paths.Browser(a.Home))
			// Not stamped until it is set up, so the first reading follows
			// the sign-in at once.
			if len(profiles) == 0 {
				continue
			}
			// A window closed since its profile's last reading is read in
			// the round the app asks for when it sees the window close
			// (Desktop.watchSignIns), not in the next minute's (seen
			// 2026-12-05: the round came 3 s after the close and left the
			// reading to the next).
			closed = slices.ContainsFunc(profiles, func(c accountusage.ClaudeProfile) bool {
				return c.SignInAt.After(c.AttemptAt) && !c.InUse
			})
		}
		if last := st.QuotaRefreshed[p.provider]; !closed && !last.IsZero() && now.Sub(last) < quotaEvery(p.provider, p.every, st, now) && !last.After(now) {
			continue
		}
		st.QuotaRefreshed[p.provider] = now
		run = append(run, due{p.provider, p.source})
	}
	if len(run) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, quotaRefreshTimeout)
	defer cancel()
	type result struct {
		provider, source string
		err              error
		took             time.Duration
	}
	results := make([]result, len(run))
	var wg sync.WaitGroup
	for i, p := range run {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t0 := time.Now()
			err := a.RefreshQuota(ctx, p.provider)
			results[i] = result{p.provider, label(p), err, time.Since(t0)}
		}()
	}
	wg.Wait()
	var parts []string
	for _, r := range results {
		if r.err != nil {
			if st.QuotaFailed == nil {
				st.QuotaFailed = map[string]time.Time{}
			}
			st.QuotaFailed[r.provider] = now
		} else {
			delete(st.QuotaFailed, r.provider)
		}
		switch {
		case r.err == nil:
			parts = append(parts, fmt.Sprintf("%s ok (%s)", r.source, r.took.Round(100*time.Millisecond)))
		case quietQuotaErr(r.err):
		default:
			// accountusage errors are fixed, credential-free messages.
			parts = append(parts, fmt.Sprintf("%s: %v", r.source, r.err))
		}
	}
	if len(parts) > 0 {
		a.Log.Printf("quota refresh: %s", strings.Join(parts, "; "))
	}
}
