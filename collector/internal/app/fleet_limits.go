package app

// The dashboard's figures in the app (owner direction 2026-12-05: "just
// show me the dollar figures for the API and the number of ... bonus resets
// that are available ... and whether I'm signed in or signed out. I want it
// all on one line"): the app asks the server this machine uploads to for
// the rows the owner's limits page reads (GET /api/fleet/limits, with the
// machine's own token), at most once a minute after a tick, and keeps them
// in memory only. internal/dash works the page's account lines out of them;
// each Claude account's row in the app's window shows who pays, its API
// credit and its unused resets (tray.SummaryOf), and the other providers'
// rows open on their accounts the same way. The server's reader rows also say where each
// Claude account's sign-in stands on the other machines, as of their last
// upload rather than their last publish to GitHub.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/dash"
	"github.com/7-of-9/tokenmaxr/collector/internal/ghpub"
	"github.com/7-of-9/tokenmaxr/collector/internal/model"
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
	"github.com/7-of-9/tokenmaxr/collector/internal/tray"
	"github.com/7-of-9/tokenmaxr/collector/internal/upload"
)

const (
	// fleetLimitsEvery is how often the app asks the server again.
	fleetLimitsEvery = time.Minute
	// fleetLimitsTimeout bounds one request (a cold Functions host can
	// take 10-30 s).
	fleetLimitsTimeout = 40 * time.Second
)

// fleetLimits are the server's limit rows as last read (memory only).
type fleetLimits struct {
	mu   sync.Mutex
	at   time.Time
	rows []dash.Row
	// tracking is which accounts the page tracks (dash.Tracked).
	tracking map[string]bool
	// failed is the last failure logged, so a lasting one is logged once.
	failed string
	// force is how many of the next reads ask the server whatever the
	// time (due).
	force int
}

// due makes the next two reads ask the server at once: a reading of this
// machine's was just made, and its rows go up in the tick that is running
// or the next one, so the window shows them as soon as they are there.
func (f *fleetLimits) due() {
	f.mu.Lock()
	f.force = 2
	f.mu.Unlock()
}

// read asks the server for the rows when due and reports whether it got
// them. A machine that uploads to no server reads nothing.
func (f *fleetLimits) read(ctx context.Context, a *App) bool {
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
	due := f.at.IsZero() || now.Sub(f.at) >= fleetLimitsEvery || now.Before(f.at) || f.force > 0
	if due {
		f.at = now
		f.force = max(f.force-1, 0)
	}
	f.mu.Unlock()
	if !due {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, fleetLimitsTimeout)
	defer cancel()
	got, err := upload.NewClient(cfg.Server(), sec.Token, a.Version).GetFleetLimits(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil {
		msg := err.Error()
		if upload.Code(err) == http.StatusNotFound {
			msg = "the server does not offer them yet"
		}
		if msg != f.failed {
			a.Log.Printf("app: the dashboard's lines: %s", msg)
			f.failed = msg
		}
		return false
	}
	f.rows, f.tracking, f.failed = got.Items, got.Tracking, ""
	return true
}

// all are the rows as last read.
func (f *fleetLimits) all() []dash.Row {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rows
}

// choices are which accounts the page tracks, as last read.
func (f *fleetLimits) choices() map[string]bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tracking
}

// withServerRows are the fleet's owner files with the server's rows added
// as one more: a row the server holds a reading of as new or newer (the
// same id) is left out of the owner files, so each row counts once, as its
// newest reading.
func withServerRows(owners []fleetOwner, rows []dash.Row) []fleetOwner {
	if len(rows) == 0 {
		return owners
	}
	newest := make(map[string]time.Time, len(rows))
	server := fleetOwner{Rows: make([]ghpub.OwnerRow, 0, len(rows))}
	for _, r := range rows {
		at, _ := time.Parse(time.RFC3339, r.ObservedAt)
		if held, ok := newest[r.ID]; !ok || at.After(held) {
			newest[r.ID] = at
		}
		server.Rows = append(server.Rows, ownerRow(r))
	}
	out := make([]fleetOwner, 0, len(owners)+1)
	for _, o := range owners {
		kept := fleetOwner{Label: o.Label}
		for _, r := range o.Rows {
			at, _ := time.Parse(time.RFC3339, r.ObservedAt)
			if held, ok := newest[r.ID]; ok && !at.After(held) {
				continue
			}
			kept.Rows = append(kept.Rows, r)
		}
		out = append(out, kept)
	}
	return append(out, server)
}

// ownerRow is a server row as an owner file has it.
func ownerRow(r dash.Row) ghpub.OwnerRow {
	o := ghpub.OwnerRow{
		ID: r.ID, Provider: r.Provider, Source: r.Source, Acct: r.Acct, AcctQ: r.AcctQ, Plan: r.Plan,
		Window: r.Window, Scope: r.Scope, Name: r.Name, Label: r.Label, Detail: r.Detail, ResetsAt: r.ResetsAt,
		ObservedAt: r.ObservedAt, Status: r.Status, UsedPercent: r.UsedPercent, Count: r.Count, Currency: r.Currency,
		Org: r.Org, OrgKind: r.OrgKind, QuotaSource: r.QuotaSource,
	}
	if r.Remaining != nil {
		v := int64(*r.Remaining)
		o.Remaining = &v
	}
	if r.Total != nil {
		v := int64(*r.Total)
		o.Total = &v
	}
	return o
}

// accountLines sums up the dashboard's lines for the Claude accounts' rows
// (by account hash) and lists the other providers' accounts, each
// provider's most available first, as the page orders them. An account the
// page does not track (its Other list; tracking) is marked Other: a Claude
// login is when none of its lines is tracked.
func accountLines(web []webAccount, rows []dash.Row, tracking map[string]bool, now time.Time) (claude []tray.AccountSummary, others []tray.ProviderAccounts) {
	claude = make([]tray.AccountSummary, len(web))
	if len(rows) == 0 {
		return claude, nil
	}
	accounts := dash.Build(rows, now)
	byProvider := map[string][]dash.Account{}
	var order []string
	for _, a := range accounts {
		if _, ok := byProvider[a.Provider]; !ok {
			order = append(order, a.Provider)
		}
		byProvider[a.Provider] = append(byProvider[a.Provider], a)
	}
	for _, p := range order {
		sorted := dash.SortByAvailability(byProvider[p])
		if p == model.ProviderAnthropic {
			for i, w := range web {
				var mine []dash.Account
				tracked := false
				for _, a := range sorted {
					if a.Acct != "" && a.Acct == w.Acct {
						mine = append(mine, a)
						tracked = tracked || dash.Tracked(tracking, a)
					}
				}
				claude[i] = tray.SummaryOf(mine, now)
				claude[i].Other = len(mine) > 0 && !tracked
			}
			continue
		}
		pa := tray.ProviderAccounts{Provider: p}
		for _, a := range sorted {
			name := strings.TrimSpace(a.Email)
			if name == "" {
				name = "Unknown account"
			}
			sum := tray.SummaryOf([]dash.Account{a}, now)
			sum.Other = !dash.Tracked(tracking, a)
			pa.Accounts = append(pa.Accounts, tray.OtherAccount{Name: name, Summary: sum})
		}
		pa.Name = byProvider[p][0].Tool
		others = append(others, pa)
	}
	slices.SortStableFunc(others, func(x, y tray.ProviderAccounts) int { return providerRank(x.Provider) - providerRank(y.Provider) })
	return claude, others
}

// providerRank is the page's provider order.
func providerRank(p string) int {
	if i := slices.Index([]string{"anthropic", "openai", "xai", "cursor", "google"}, p); i >= 0 {
		return i
	}
	return 5
}
