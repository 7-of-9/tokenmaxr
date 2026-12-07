package app

// The fleet's Claude accounts in the app (owner direction 2026-12-04: "all
// Claude accounts in the fleet, and their respective web-signin-status,
// across the entire fleet"): under the Claude row, the app's window lists
// every Claude account any machine of the fleet reports and where its
// sign-in to the Claude website stands (tray.WebRows): signed in on this
// machine or on others, signed out, or read nowhere, and then its row opens
// the sign-in window here.
//
// What the other machines say comes from the usage repository: each
// machine publishes its plan meters there encrypted for the owner
// (owner.json, ghpub), among them one "reader" row per account it reads
// from the website, and every machine of the fleet holds the key that
// opens them. The desktop app reads those files every ten minutes, only
// the ones that changed, and keeps them in memory; nothing of them is
// written to disk. A machine that does not publish to GitHub lists only
// the accounts signed in here. This machine's own sign-ins are read from
// its browser profiles, so a sign-in shows here at once.

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/accountusage"
	"github.com/7-of-9/tokenmaxr/collector/internal/ghpub"
	"github.com/7-of-9/tokenmaxr/collector/internal/limits"
	"github.com/7-of-9/tokenmaxr/collector/internal/model"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
	"github.com/7-of-9/tokenmaxr/collector/internal/tray"
)

const (
	// fleetOwnersEvery is how often the app lists the repository's owner
	// files again.
	fleetOwnersEvery = 10 * time.Minute
	// fleetOwnersTimeout bounds one reading.
	fleetOwnersTimeout = 30 * time.Second
	// fleetReaderStale is how old another machine's reader row may be: a
	// machine commits its owner.json when what it says changed and at least
	// daily, so its rows are up to a day old while it runs.
	fleetReaderStale = 36 * time.Hour
	// webOpeningGrace is how long a sign-in window just asked for counts as
	// open before the browser is seen holding its profile.
	webOpeningGrace = 20 * time.Second
)

// fleetOwner is one machine's owner.json, opened.
type fleetOwner struct {
	// Label is the machine's name ("" before collector 0.4.31).
	Label string
	Rows  []ghpub.OwnerRow
}

// fleetOwners are the fleet's owner files as last read (memory only).
type fleetOwners struct {
	mu sync.Mutex
	// repo is the repository and branch they were read from, at when it
	// was last listed.
	repo string
	at   time.Time
	// shas are the files' blob ids as read (a file is read again when its
	// id changes); owners the files, by path.
	shas   map[string]string
	owners map[string]fleetOwner
}

// ownerMachine is the machine id of an owner.json path ("" for any other).
func ownerMachine(path string) string {
	id, ok := strings.CutPrefix(path, "data/machines/")
	if !ok {
		return ""
	}
	id, ok = strings.CutSuffix(id, "/owner.json")
	if !ok || id == "" || strings.Contains(id, "/") {
		return ""
	}
	return id
}

// read reads the fleet's owner files from the usage repository when due
// (the desktop app does, after a tick: it is what shows them). It reports
// whether it read any. A failure is logged and tried again when next due.
func (f *fleetOwners) read(ctx context.Context, a *App) bool {
	cfg, err := store.LoadConfig(a.Home)
	if err != nil {
		return false
	}
	sec, err := store.LoadSecrets(a.Home)
	k := sec.Key()
	if err != nil || k == nil || !githubEnabled(&cfg, sec) {
		return false
	}
	now := a.Now()
	repo, branch := cfg.GitHub.Repo, cfg.GitHub.BranchOrDefault()
	f.mu.Lock()
	if f.repo != repo+"@"+branch {
		f.repo, f.at, f.shas, f.owners = repo+"@"+branch, time.Time{}, nil, nil
	}
	due := f.at.IsZero() || now.Sub(f.at) >= fleetOwnersEvery
	if due {
		f.at = now
	}
	shas, owners := f.shas, f.owners
	f.mu.Unlock()
	if !due {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, fleetOwnersTimeout)
	defer cancel()
	c := newGitHubClient(sec.GitHub.Token, a.Version)
	tree, err := c.Tree(ctx, repo, branch)
	if err != nil {
		a.Log.Printf("github: the fleet's accounts: %v", err)
		return false
	}
	nextShas, nextOwners := map[string]string{}, map[string]fleetOwner{}
	read := 0
	for _, e := range tree {
		id := ownerMachine(e.Path)
		if id == "" {
			continue
		}
		if o, ok := owners[e.Path]; ok && shas[e.Path] == e.SHA {
			nextShas[e.Path], nextOwners[e.Path] = e.SHA, o
			continue
		}
		b, err := c.GetFileAt(ctx, repo, e.Path, branch)
		if err != nil || b == nil {
			if err != nil {
				a.Log.Printf("github: the fleet's accounts: machine %s: %v", id, err)
			}
			continue
		}
		pt, err := ghpub.OpenOwner(k, id, b)
		if err != nil {
			// Another fleet's machine in the same repository, or an older
			// key: not this fleet's to read.
			nextShas[e.Path], nextOwners[e.Path] = e.SHA, fleetOwner{}
			continue
		}
		var doc struct {
			Items   []ghpub.OwnerRow   `json:"items"`
			Machine ghpub.OwnerMachine `json:"machine"`
		}
		if json.Unmarshal(pt, &doc) != nil {
			continue
		}
		nextShas[e.Path], nextOwners[e.Path] = e.SHA, fleetOwner{Label: doc.Machine.Label, Rows: doc.Items}
		read++
	}
	f.mu.Lock()
	if f.repo == repo+"@"+branch {
		f.shas, f.owners = nextShas, nextOwners
	}
	f.mu.Unlock()
	if read > 0 {
		a.Log.Printf("github: read %d machine(s)' account rows for the Claude accounts list", read)
	}
	return read > 0
}

// all are the owner files read.
func (f *fleetOwners) all() []fleetOwner {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]fleetOwner, 0, len(f.owners))
	for _, p := range slices.Sorted(maps.Keys(f.owners)) {
		out = append(out, f.owners[p])
	}
	return out
}

// webAccount is one Claude account of the fleet as the app lists it: what
// its row shows, and the account its sign-in window is opened for.
type webAccount struct {
	tray.WebAccount
	// Acct is the fleet's hash of the account, Email its address ("" when
	// no machine knows it).
	Acct, Email string
	// Line is the dashboard line a sign-in window opened from the app is
	// for, as the dashboard's own button names it (accountusage.SignInLine):
	// its personal line, else its first; the account alone when no row
	// names an organisation. With it the dashboard shows that sign-in too.
	Line accountusage.SignInLine
}

// webProfile is one of this machine's Claude browser profiles, for the
// list.
type webProfile struct {
	// Acct is the fleet's hash of the account it is signed in to ("" when
	// it never was), Email that account's, Wanted the one a sign-in window
	// was opened for.
	Acct, Email, Wanted string
	// State is the last attempt's outcome (accountusage.ReaderOK, ...).
	State string
	// Read: it has read the account's page at least once. Opening: its
	// sign-in window is open. Reading: its window was closed and the reading
	// it waits for has not run yet.
	Read, Opening, Reading bool
	// For is the account of the dashboard line its window was opened from,
	// and Status how that sign-in stands while it does not read the line
	// (accountusage.SignInStatus; "" when there is nothing to say).
	For, Status string
}

// readerRank orders a machine's reader states for an account, the one that
// says most about it first: read, a window open, being read, then the
// troubles, signed out, removed.
var readerRank = map[string]int{
	accountusage.ReaderOK: 0, accountusage.ReaderWindowOpen: 1, accountusage.ReaderReading: 2,
	accountusage.ReaderOtherAccount: 3, accountusage.ReaderBlocked: 4, accountusage.ReaderFailed: 5,
	accountusage.ReaderNotSignedIn: 6, accountusage.ReaderSignedOut: 7, accountusage.ReaderRemoved: 8,
}

// troubleWords is a trouble's reason as an account row says it.
var troubleWords = map[string]string{
	accountusage.ReaderOtherAccount: "other account signed in",
	accountusage.ReaderBlocked:      "blocked by claude.ai",
	accountusage.ReaderFailed:       "reading failed",
	accountusage.ReaderNotSignedIn:  "not signed in",
}

// webAccounts lists the fleet's Claude accounts: owners are the fleet's
// owner files, profiles this machine's own sign-ins (which say what "here"
// is, whatever this machine last published), labels its account labels
// (an email for an account no row names) and here its name in the rows.
func webAccounts(owners []fleetOwner, profiles []webProfile, labels map[string]string, here string, now time.Time) []webAccount {
	type reader struct {
		state string
		at    time.Time
	}
	type account struct {
		email   string
		line    accountusage.SignInLine
		readers map[string]reader
	}
	accts := map[string]*account{}
	get := func(acct string) *account {
		a := accts[acct]
		if a == nil {
			a = &account{readers: map[string]reader{}}
			accts[acct] = a
		}
		return a
	}
	// put keeps, per machine, the state that says most (readerRank; a
	// state no collector sends yet counts as a failed reading), the newest
	// of equals; another machine's row older than fleetReaderStale is left
	// out.
	put := func(a *account, machine, state string, at time.Time) {
		if machine != tray.WebHere && now.Sub(at) > fleetReaderStale {
			return
		}
		rank, ok := readerRank[state]
		if !ok {
			state, rank = accountusage.ReaderFailed, readerRank[accountusage.ReaderFailed]
		}
		if held, ok := a.readers[machine]; ok && (readerRank[held.state] < rank || readerRank[held.state] == rank && !at.After(held.at)) {
			return
		}
		a.readers[machine] = reader{state: state, at: at}
	}
	here = strings.TrimSpace(here)
	for _, o := range owners {
		for _, r := range o.Rows {
			if r.Provider != model.ProviderAnthropic || r.Source != model.SourceClaudeCode || r.Acct == "" {
				continue
			}
			a := get(r.Acct)
			if e := limits.EmailOf(r.Label); e != "" && a.email == "" {
				a.email = e
			}
			if r.Org != "" && linkKinds[r.OrgKind] {
				l := accountusage.SignInLine{Acct: r.Acct, Org: r.Org, Kind: r.OrgKind}
				if !a.line.Complete() || lineBefore(l, a.line) {
					a.line = l
				}
			}
			if r.Window != "resets" || r.Scope != limits.ReaderScope {
				continue
			}
			machine := strings.TrimSpace(r.Detail)
			if machine == "" {
				machine = strings.TrimSpace(o.Label)
			}
			if machine == "" || machine == here {
				continue // this machine's own are its profiles
			}
			at, _ := time.Parse(time.RFC3339, r.ObservedAt)
			put(a, machine, r.Status, at)
		}
	}
	opening, reading := map[string]bool{}, map[string]bool{} // by lower-case email
	for _, p := range profiles {
		for _, e := range []string{p.Wanted, p.Email} {
			if e != "" && p.Opening {
				opening[strings.ToLower(e)] = true
			}
			if e != "" && p.Reading {
				reading[strings.ToLower(e)] = true
			}
		}
		if p.For != "" && p.Status != "" && p.Status != accountusage.ReaderRemoved {
			put(get(p.For), tray.WebHere, p.Status, now)
		}
		if p.Acct == "" {
			continue
		}
		a := get(p.Acct)
		if e := limits.EmailOf(p.Email); e != "" {
			a.email = e // what the website itself says
		}
		state := p.State
		if state != accountusage.ReaderOK && state != accountusage.ReaderSignedOut {
			// An attempt that failed for another reason (no browser, a
			// timeout) says nothing about the sign-in.
			state = accountusage.ReaderSignedOut
			if p.Read {
				state = accountusage.ReaderOK
			}
		}
		put(a, tray.WebHere, state, now)
	}
	out := make([]webAccount, 0, len(accts))
	for acct, a := range accts {
		if a.email == "" {
			a.email = limits.EmailOf(labels[acct])
		}
		w := webAccount{Acct: acct, Email: a.email, Line: a.line}
		if !w.Line.Complete() {
			w.Line = accountusage.SignInLine{Acct: acct}
		}
		w.Name = a.email
		if w.Name == "" {
			w.Name = "account " + strings.TrimPrefix(acct, "a_")[:min(8, len(strings.TrimPrefix(acct, "a_")))]
		}
		var in, open, being, lapsed []string
		trouble, why := []string(nil), ""
		for _, m := range slices.Sorted(maps.Keys(a.readers)) {
			r := a.readers[m]
			switch r.state {
			case accountusage.ReaderRemoved, accountusage.ReaderNotSignedIn:
				// Not read there: a window closed before the sign-in was
				// done says nothing (older collectors still send it).
			case accountusage.ReaderOK:
				in = append(in, m)
			case accountusage.ReaderWindowOpen:
				open = append(open, m)
			case accountusage.ReaderReading:
				being = append(being, m)
			case accountusage.ReaderSignedOut:
				lapsed = append(lapsed, m)
			default:
				// The machines that share the first trouble's reason.
				if w := troubleWords[r.state]; why == "" || w == why {
					why = w
					trouble = append(trouble, m)
				}
			}
		}
		hereFirst := func(ms []string) []string {
			if i := slices.Index(ms, tray.WebHere); i > 0 {
				ms = slices.Insert(slices.Delete(ms, i, i+1), 0, tray.WebHere)
			}
			return ms
		}
		switch {
		case len(in) > 0:
			w.State, w.Where = tray.WebSignedIn, hereFirst(in)
		case a.email != "" && opening[strings.ToLower(a.email)]:
			w.State = tray.WebOpening
		case len(open) > 0:
			w.State, w.Where = tray.WebOpening, hereFirst(open)
		case len(being) > 0:
			w.State, w.Where = tray.WebReading, hereFirst(being)
		case a.email != "" && reading[strings.ToLower(a.email)]:
			w.State, w.Where = tray.WebReading, []string{tray.WebHere}
		case len(trouble) > 0:
			w.State, w.Where, w.Why = tray.WebTrouble, hereFirst(trouble), why
		case len(lapsed) > 0:
			w.State, w.Where = tray.WebSignedOut, hereFirst(lapsed)
		default:
			w.State = tray.WebNeeded
		}
		out = append(out, w)
	}
	// By email, the accounts no machine can name last: a stable order, so a
	// row stays where it is from one redraw to the next.
	slices.SortFunc(out, func(x, y webAccount) int {
		if (x.Email == "") != (y.Email == "") {
			if x.Email == "" {
				return 1
			}
			return -1
		}
		if c := strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)); c != 0 {
			return c
		}
		return strings.Compare(x.Acct, y.Acct)
	})
	return out
}

// claudeWebAccounts is the fleet's Claude accounts as the app lists them
// now, from the owner files read (owners) and this machine's profiles.
func (a *App) claudeWebAccounts(cfg *store.Config, sec store.Secrets, owners []fleetOwner) []webAccount {
	k := sec.Key()
	if k == nil {
		return nil
	}
	now := a.Now()
	hashOf := func(id string) string { return model.AccountHash(k, model.ProviderAnthropic, id) }
	var profiles []webProfile
	for _, p := range accountusage.ClaudeProfiles(paths.Browser(a.Home)) {
		if p.ConsoleOnly {
			continue // a window for a Console sign-in alone reads no account here
		}
		pending := p.SignInAt.After(p.AttemptAt)
		wp := webProfile{Email: p.Email, Wanted: p.Wanted, State: p.State, Read: !p.ReadAt.IsZero(),
			// A window opened since the last attempt (the hidden reading
			// holds the profile too, briefly). The browser takes a moment
			// to take the profile, so a window just opened counts.
			Opening: pending && (p.InUse || now.Sub(p.SignInAt) < webOpeningGrace)}
		wp.Reading = pending && !wp.Opening
		if p.AccountUUID != "" {
			wp.Acct = hashOf(p.AccountUUID)
		}
		if status, _, ok := p.SignInStatus(hashOf, now); ok {
			wp.For, wp.Status = p.For.Acct, status
		}
		profiles = append(profiles, wp)
	}
	return webAccounts(owners, profiles, cfg.AccountLabels, cfg.MachineLabel, now)
}

// signInClaude opens the sign-in window for a Claude account here: the
// profile that reads it already, else one never signed in, else a new one
// (accountusage.SignInFor). line is the dashboard line it is for (its
// account alone from the app's own rows). The log never holds the email.
func (a *App) signInClaude(email string, line accountusage.SignInLine, from string) error {
	var hashOf func(string) string
	if sec, err := store.LoadSecrets(a.Home); err == nil {
		if k := sec.Key(); len(k) > 0 {
			hashOf = func(uuid string) string { return model.AccountHash(k, model.ProviderAnthropic, uuid) }
		}
	}
	p, err := accountusage.SignInFor(paths.Browser(a.Home), email, line, hashOf, a.Now())
	if err != nil {
		return err
	}
	if a.Log != nil {
		a.Log.Printf("claude-web: sign-in window #%d opened from %s", p.Slot, from)
	}
	return nil
}

// lineBefore orders the lines an account's rows name, for the one a sign-in
// opened from the app is for: its personal line first, then by kind and
// organisation, so the choice holds from one reading to the next.
func lineBefore(x, y accountusage.SignInLine) bool {
	if (x.Kind == "personal") != (y.Kind == "personal") {
		return x.Kind == "personal"
	}
	if x.Kind != y.Kind {
		return x.Kind < y.Kind
	}
	return x.Org < y.Org
}

// openClaudeUsage opens, in the profile here that reads the account acct,
// its window on claude.ai's usage page (accountusage.OpenClaudeUsage), with
// a Console sign-in tab first when console asks for one or the profile is
// not signed in to the Console.
func (a *App) openClaudeUsage(acct string, console bool, from string) error {
	sec, err := store.LoadSecrets(a.Home)
	k := sec.Key()
	if err != nil || len(k) == 0 {
		return errors.New("this machine holds no fleet key")
	}
	hashOf := func(uuid string) string { return model.AccountHash(k, model.ProviderAnthropic, uuid) }
	p, err := accountusage.OpenClaudeUsage(paths.Browser(a.Home), acct, hashOf, a.Now(), console)
	if err != nil {
		return err
	}
	if a.Log != nil {
		a.Log.Printf("claude-web: usage window #%d opened from %s", p.Slot, from)
	}
	return nil
}

// consoleSignIn opens a window here to sign in to the Console for a Claude
// account (accountusage.ConsoleSignInFor): its own window where a profile
// here reads it, else one on the Console's sign-in page alone. A Console
// sign-in counts on whichever machine it is made (owner direction
// 2026-12-07). The log never holds the email.
func (a *App) consoleSignIn(email string, line accountusage.SignInLine, from string) error {
	var hashOf func(string) string
	if sec, err := store.LoadSecrets(a.Home); err == nil {
		if k := sec.Key(); len(k) > 0 {
			hashOf = func(uuid string) string { return model.AccountHash(k, model.ProviderAnthropic, uuid) }
		}
	}
	p, err := accountusage.ConsoleSignInFor(paths.Browser(a.Home), email, line, hashOf, a.Now())
	if err != nil {
		return err
	}
	if a.Log != nil {
		if p.ConsoleOnly {
			a.Log.Printf("claude-web: Console sign-in window #%d opened from %s", p.Slot, from)
		} else {
			a.Log.Printf("claude-web: usage window #%d opened from %s, with the Console's sign-in", p.Slot, from)
		}
	}
	return nil
}

// openConsoleBilling opens the Console's billing page for a Claude account
// here (accountusage.OpenConsoleBilling): in the profile signed in to the
// Console for it here, else in the account's own, where the Console asks
// for its sign-in first. The log never holds the email.
func (a *App) openConsoleBilling(email string, line accountusage.SignInLine, from string) error {
	var hashOf func(string) string
	if sec, err := store.LoadSecrets(a.Home); err == nil {
		if k := sec.Key(); len(k) > 0 {
			hashOf = func(uuid string) string { return model.AccountHash(k, model.ProviderAnthropic, uuid) }
		}
	}
	p, err := accountusage.OpenConsoleBilling(paths.Browser(a.Home), email, line, hashOf, a.Now())
	if err != nil {
		return err
	}
	if a.Log != nil {
		a.Log.Printf("claude-web: Console billing window #%d opened from %s", p.Slot, from)
	}
	return nil
}

// signInWatchEvery is how often the desktop app looks at this machine's
// sign-in windows (Desktop.watchSignIns).
const signInWatchEvery = 2 * time.Second

// openSignIns are this machine's profiles with a window open since their
// last reading (a sign-in or usage window, or the hidden reading itself), and
// those whose window is closed and whose reading has not run yet, by number.
func openSignIns(browserDir string) (open, due map[int]bool) {
	open, due = map[int]bool{}, map[int]bool{}
	for _, p := range accountusage.ClaudeProfiles(browserDir) {
		if !p.SignInAt.After(p.AttemptAt) {
			continue
		}
		if p.InUse {
			open[p.Slot] = true
		} else {
			due[p.Slot] = true
		}
	}
	return open, due
}

// watchSignIns notices at once a window opened or closed on one of this
// machine's Claude profiles (owner report 2026-12-05: he closed the sign-in
// window and the app still said it was open, until its next round, up to a
// minute later). A window opened, here or from a dashboard link handled by
// another process, redraws the list; one closed with its reading still to
// run asks for a round now, which runs it and sends the result, and redraws.
// A window still open is read as soon as it is signed in (readWindow).
func (d *Desktop) watchSignIns() {
	t := time.NewTicker(signInWatchEvery)
	defer t.Stop()
	dir := paths.Browser(d.a.Home)
	was, _ := openSignIns(dir)
	w := windowReads{next: map[int]time.Time{}, failed: map[int]string{}, done: make(chan windowRead, 1)}
	for {
		select {
		case <-d.ctx.Done():
			return
		case r := <-w.done:
			w.finished(d, r)
			continue
		case <-t.C:
		}
		w.start(d, dir)
		open, due := openSignIns(dir)
		changed, closed := len(open) != len(was), false
		for s := range was {
			if !open[s] {
				changed = true
				closed = closed || due[s]
			}
		}
		was = open
		if closed {
			d.limits.due()
			d.requestTick(tickPlain)
		}
		if changed {
			d.load(nil)
			d.Refresh()
		}
	}
}

// windowReadEvery is how often an open window that is not signed in yet is
// looked at again; windowReadRetry how long after a first reading that
// failed, windowLaterRetry after a later one (read on the hourly turn while
// the window stays open).
const (
	windowReadEvery  = 4 * time.Second
	windowReadRetry  = 20 * time.Second
	windowLaterRetry = 10 * time.Minute
	windowReadFor    = 45 * time.Second
)

// windowReads are the readings of open windows (owner direction
// 2026-12-05: "I don't want it to have to close the window, I just want it
// to read ... immediately"): one at a time, each window looked at every few
// seconds until it is signed in (accountusage.ReadClaudeWebWindow), then
// read there; the window is left open on the usage page.
type windowReads struct {
	running bool
	next    map[int]time.Time
	failed  map[int]string // the last failure logged, by slot
	done    chan windowRead
}

type windowRead struct {
	slot int
	err  error
	// first: the reading just after the window was opened, which takes its
	// tab to the usage page; later ones read where the tab is.
	first bool
}

// start begins the reading of the first open window that is due.
func (w *windowReads) start(d *Desktop, dir string) {
	if w.running {
		return
	}
	now := time.Now()
	for _, p := range accountusage.ClaudeProfiles(dir) {
		if !p.WindowDue(d.a.Now()) || now.Before(w.next[p.Slot]) {
			continue
		}
		w.running, w.next[p.Slot] = true, now.Add(windowReadEvery)
		go func(p accountusage.ClaudeProfile) {
			ctx, cancel := context.WithTimeout(d.ctx, windowReadFor)
			defer cancel()
			_, err := accountusage.ReadClaudeWebWindow(ctx, p.Dir, paths.ClaudeSite(d.a.Home), d.a.Now())
			w.done <- windowRead{slot: p.Slot, err: err, first: p.SignInAt.After(p.AttemptAt) || p.AttemptAt.IsZero()}
		}(p)
		return
	}
}

// finished takes a reading's outcome: a reading made sends its rows up now
// and the window shows them as soon as the server has them; a failure is
// logged once and tried again later.
func (w *windowReads) finished(d *Desktop, r windowRead) {
	w.running = false
	switch {
	case errors.Is(r.err, accountusage.ErrWebNotYet):
		return
	case r.err != nil:
		w.next[r.slot] = time.Now().Add(windowReadRetry)
		if !r.first {
			w.next[r.slot] = time.Now().Add(windowLaterRetry)
		}
		if msg := r.err.Error(); msg != w.failed[r.slot] {
			w.failed[r.slot] = msg
			d.a.Log.Printf("claude-web: #%d could not be read in its open window: %s", r.slot, msg)
		}
		return
	}
	// Read every minute while open: logged when first read, and when read
	// again after a failure, not every minute.
	recovered := w.failed[r.slot] != ""
	delete(w.failed, r.slot)
	switch {
	case r.first:
		d.a.Log.Printf("claude-web: #%d read in its open window, which stays open on the usage page", r.slot)
	case recovered:
		d.a.Log.Printf("claude-web: #%d read again in its open window", r.slot)
	}
	d.limits.due()
	d.requestTick(tickPlain)
	d.load(nil)
	d.Refresh()
}
