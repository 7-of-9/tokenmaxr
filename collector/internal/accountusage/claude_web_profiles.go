package accountusage

// The collector's Claude browser profiles: one per Claude account, since a
// browser profile is signed in to one claude.ai account at a time. They live
// in <collector home>/browser: "claude" is number 1, "claude-2" number 2,
// and so on. Each keeps, beside the browser's own files, which browser made
// it (browserFile) and how its last reading went (readerFile).
//
// Across a fleet nothing is assigned: each machine reads the profiles it
// holds, and the server keeps the newest reading of each account, so an
// account may be signed in on one machine or on several. The dashboard
// shows, for each Claude account, which machines read it and whether their
// sign-in still works.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// readerFile holds a profile's ClaudeReader.
const readerFile = "tokenmaxr-reader.json"

// How often each profile is read, and how soon again after a failure that
// will probably pass (a slow page). Signed out, it is tried hourly: the
// owner may have signed in again meanwhile.
const (
	ClaudeWebEvery = time.Hour
	claudeWebRetry = 10 * time.Minute
	// claudeWebEach bounds one profile's reading; claudeWebLeave is the
	// time a round leaves itself before starting another profile.
	claudeWebEach  = 25 * time.Second
	claudeWebLeave = 12 * time.Second
)

// ErrNothingDue: no profile was due for a reading this round.
var ErrNothingDue = errors.New("no Claude sign-in due for a reading")

// ClaudeReader is a profile's own record of its readings.
type ClaudeReader struct {
	AccountUUID string   `json:"accountUuid,omitempty"`
	Email       string   `json:"email,omitempty"`
	Orgs        []string `json:"organizations,omitempty"`
	// State is how the last attempt went: "" (never), ReaderOK,
	// ReaderSignedOut or "error" (with Error).
	State     string    `json:"state,omitempty"`
	Error     string    `json:"error,omitempty"`
	AttemptAt time.Time `json:"attemptAt,omitzero"`
	ReadAt    time.Time `json:"readAt,omitzero"`
	// Wanted is the account a sign-in window was opened for (the
	// dashboard's button names it), kept until an account is signed in.
	Wanted string `json:"wanted,omitempty"`
	// SignInAt is when a sign-in window was last opened: the profile is
	// read as soon as that window is closed.
	SignInAt time.Time `json:"signInAt,omitzero"`
	// UsageQuery is the query the usage page put on its usage request at
	// the last reading, for a reading in an open tab, which asks itself.
	UsageQuery string `json:"usageQuery,omitempty"`
	// Console is how the Console stood at the last reading (ConsoleOK,
	// ConsoleSignedOut; "" when no organisation's credit is linked to one):
	// while it is signed out, the account's window opens a Console sign-in
	// tab beside the usage page (claude_console.go).
	Console string `json:"console,omitempty"`
	// ConsoleReadAt is when the Console last answered a reading of this
	// profile (consoleTabEvery).
	ConsoleReadAt time.Time `json:"consoleReadAt,omitzero"`
	// For is the dashboard line the last sign-in window was opened from
	// (its button names it): until this profile reads that account and
	// organisation, the machine reports how the sign-in stands on that line
	// (SignInStatus). Kept after a reading, so a line the reading did not
	// cover is told so.
	For SignInLine `json:"for,omitzero"`
	// ConsoleOnly: the profile was opened for the Console sign-in of an
	// account another machine reads on claude.ai (ConsoleSignInFor). It is
	// never signed in to claude.ai: its readings ask the Console alone, and
	// it is not one of this machine's accounts.
	ConsoleOnly bool `json:"consoleOnly,omitempty"`
}

// SignInLine is a dashboard line: the account and organisation as the fleet
// hashes them, and the organisation's kind ("personal", "team",
// "enterprise").
type SignInLine struct {
	Acct string `json:"acct,omitempty"`
	Org  string `json:"org,omitempty"`
	Kind string `json:"kind,omitempty"`
}

// Complete reports whether l names a whole line (a link from an older
// dashboard names the account only).
func (l SignInLine) Complete() bool { return l.Acct != "" && l.Org != "" && l.Kind != "" }

// ClaudeProfile is one of the collector's Claude browser profiles.
type ClaudeProfile struct {
	Slot int
	Dir  string
	ClaudeReader
	// InUse: a browser window is open on it (the sign-in window).
	InUse bool
}

var profileName = regexp.MustCompile(`^claude(?:-([1-9][0-9]{0,2}))?$`)

func claudeProfileDir(browserDir string, slot int) string {
	if slot == 1 {
		return filepath.Join(browserDir, "claude")
	}
	return filepath.Join(browserDir, "claude-"+strconv.Itoa(slot))
}

// ClaudeProfiles lists the profiles set up in browserDir, by number.
func ClaudeProfiles(browserDir string) []ClaudeProfile {
	entries, _ := os.ReadDir(browserDir)
	var out []ClaudeProfile
	for _, e := range entries {
		m := profileName.FindStringSubmatch(e.Name())
		if m == nil || !e.IsDir() {
			continue
		}
		slot := 1
		if m[1] != "" {
			slot, _ = strconv.Atoi(m[1])
		}
		dir := filepath.Join(browserDir, e.Name())
		if slot < 1 || !ClaudeWebSetUp(dir) {
			continue
		}
		out = append(out, ClaudeProfile{Slot: slot, Dir: dir, ClaudeReader: readReader(dir), InUse: profileInUse(dir)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slot < out[j].Slot })
	return out
}

// ClaudeProfileFor returns profile number slot.
func ClaudeProfileFor(browserDir string, slot int) (ClaudeProfile, error) {
	for _, p := range ClaudeProfiles(browserDir) {
		if p.Slot == slot {
			return p, nil
		}
	}
	return ClaudeProfile{}, fmt.Errorf("there is no Claude sign-in number %d here", slot)
}

// AddClaudeProfile opens a sign-in window for the account email ("" for
// any): in the profile that reads it already, else in one that was never
// signed in (so a window closed unused leaves no trail of empty profiles),
// else in a new one, numbered with the lowest free number.
// passkeys asks for a window that offers passkeys whatever the machine
// (ClaudeWebLogin).
func AddClaudeProfile(browserDir, email string, passkeys bool) (ClaudeProfile, error) {
	return signInFor(browserDir, email, SignInLine{}, nil, time.Now(), passkeys)
}

// SignInFor opens a sign-in window for the Claude account the dashboard's
// button names: line, its account and organisation as the fleet hashes
// them (hashOf hashes a profile's account the same way; nil or an empty
// line.Acct to match by email only), and its email. The profile chosen is
// the one that reads that account, else one opened for it before and not
// signed in yet, else one never signed in whose window is closed, else a
// new one.
func SignInFor(browserDir, email string, line SignInLine, hashOf func(accountUUID string) string, now time.Time) (ClaudeProfile, error) {
	return signInFor(browserDir, email, line, hashOf, now, false)
}

func signInFor(browserDir, email string, line SignInLine, hashOf func(accountUUID string) string, now time.Time, passkeys bool) (ClaudeProfile, error) {
	profiles := ClaudeProfiles(browserDir)
	pick := -1
	match := func(ok func(p ClaudeProfile) bool) {
		for i, p := range profiles {
			// A window for a Console sign-in alone is never a claude.ai one.
			if pick < 0 && !p.ConsoleOnly && ok(p) {
				pick = i
			}
		}
	}
	if acct := line.Acct; acct != "" && hashOf != nil {
		match(func(p ClaudeProfile) bool { return p.AccountUUID != "" && hashOf(p.AccountUUID) == acct })
		match(func(p ClaudeProfile) bool { return p.AccountUUID == "" && p.For.Acct == acct })
	}
	if email != "" {
		match(func(p ClaudeProfile) bool { return strings.EqualFold(p.Email, email) })
		match(func(p ClaudeProfile) bool { return p.AccountUUID == "" && strings.EqualFold(p.Wanted, email) })
	}
	match(func(p ClaudeProfile) bool { return p.AccountUUID == "" && !p.InUse && (p.Wanted == "" || email != "") })
	var p ClaudeProfile
	if pick >= 0 {
		p = profiles[pick]
	} else {
		taken := map[int]bool{}
		for _, x := range profiles {
			taken[x.Slot] = true
		}
		slot := 1
		for taken[slot] {
			slot++
		}
		if slot > 999 {
			return ClaudeProfile{}, errors.New("too many Claude sign-ins")
		}
		p = ClaudeProfile{Slot: slot, Dir: claudeProfileDir(browserDir, slot)}
		// A folder left by an earlier profile that was never set up.
		os.RemoveAll(p.Dir)
	}
	if email == "" {
		email = p.Email
	}
	if err := openSignIn(p, email, line, now, passkeys); err != nil {
		return ClaudeProfile{}, err
	}
	p.InUse = true
	return p, nil
}

// openSignIn opens profile p's sign-in window for email, noting it so that
// the profile is read as soon as the window is closed, and, when the
// dashboard named its line, that line.
func openSignIn(p ClaudeProfile, email string, line SignInLine, now time.Time, passkeys bool) error {
	if err := ClaudeWebLogin(p.Dir, email, p.Slot, passkeys); err != nil {
		return err
	}
	r := readReader(p.Dir)
	if r.AccountUUID == "" && email != "" {
		r.Wanted = email
	}
	if line.Complete() {
		r.For = line
	}
	r.SignInAt = now.UTC().Truncate(time.Second)
	writeReader(p.Dir, r)
	return nil
}

// OpenClaudeUsage opens, in the profile that reads the account acct (as
// hashOf hashes accounts), a window on claude.ai's usage page
// (ClaudeWebUsage), with the Console's sign-in first when console asks for
// it. Like a sign-in window,
// it is noted so that the profile is read again as soon as the window is
// closed. ErrNoProfile when no profile here reads the account.
func OpenClaudeUsage(browserDir, acct string, hashOf func(accountUUID string) string, now time.Time, console bool) (ClaudeProfile, error) {
	if acct == "" || hashOf == nil {
		return ClaudeProfile{}, ErrNoProfile
	}
	for _, p := range ClaudeProfiles(browserDir) {
		if p.AccountUUID == "" || hashOf(p.AccountUUID) != acct {
			continue
		}
		return openUsage(p, now, console)
	}
	return ClaudeProfile{}, ErrNoProfile
}

// ErrNoProfile: no profile here reads the account.
var ErrNoProfile = errors.New("no profile here reads that account")

// ConsoleSignInFor opens, for the Claude account on the dashboard line line
// (hashOf hashes a profile's account as the fleet does) with email, a window
// to sign in to the Console: the account's own window, on its usage page
// with the Console's sign-in in front, where a profile here reads it; else
// a window on the Console's sign-in page alone, in the profile opened for
// that account's Console before, else in a new one (ConsoleOnly). Owner
// direction 2026-12-07: a Console sign-in counts wherever it is made.
func ConsoleSignInFor(browserDir, email string, line SignInLine, hashOf func(accountUUID string) string, now time.Time) (ClaudeProfile, error) {
	if p, err := OpenClaudeUsage(browserDir, line.Acct, hashOf, now, true); !errors.Is(err, ErrNoProfile) {
		return p, err
	}
	profiles := ClaudeProfiles(browserDir)
	pick := -1
	for i, p := range profiles {
		if pick < 0 && p.ConsoleOnly && ((line.Acct != "" && p.For.Acct == line.Acct) || (email != "" && strings.EqualFold(p.Wanted, email))) {
			pick = i
		}
	}
	var p ClaudeProfile
	if pick >= 0 {
		p = profiles[pick]
	} else {
		taken := map[int]bool{}
		for _, x := range profiles {
			taken[x.Slot] = true
		}
		slot := 1
		for taken[slot] {
			slot++
		}
		if slot > 999 {
			return ClaudeProfile{}, errors.New("too many Claude sign-ins")
		}
		p = ClaudeProfile{Slot: slot, Dir: claudeProfileDir(browserDir, slot)}
		os.RemoveAll(p.Dir)
	}
	if err := ClaudeConsoleWindow(p.Dir, email, p.Slot); err != nil {
		return ClaudeProfile{}, err
	}
	r := readReader(p.Dir)
	r.ConsoleOnly = true
	if email != "" {
		r.Wanted = email
	}
	if line.Acct != "" {
		r.For = line
	}
	r.SignInAt = now.UTC().Truncate(time.Second)
	writeReader(p.Dir, r)
	p.ClaudeReader, p.InUse = r, true
	return p, nil
}

// OpenConsoleBilling opens the Console's billing page (what is left of the
// plan's API credit) for the Claude account on the dashboard line line, with
// email (owner direction 2026-12-07: "If I click on the API spend, I want to
// go to the console page to see my API"): in a profile here signed in to the
// Console for it, else in the profile that reads it here or the one opened
// for its Console before, where the Console asks for its sign-in first,
// else (nothing here knows the account) on the Console's sign-in page in a
// profile of its own (ConsoleSignInFor).
func OpenConsoleBilling(browserDir, email string, line SignInLine, hashOf func(accountUUID string) string, now time.Time) (ClaudeProfile, error) {
	pick := -1
	for _, p := range ClaudeProfiles(browserDir) {
		reads := line.Acct != "" && hashOf != nil && p.AccountUUID != "" && hashOf(p.AccountUUID) == line.Acct
		opened := p.ConsoleOnly && ((line.Acct != "" && p.For.Acct == line.Acct) || (email != "" && strings.EqualFold(p.Wanted, email)))
		if !reads && !opened {
			continue
		}
		if pick < 0 || p.Console == ConsoleOK {
			pick = p.Slot
			if p.Console == ConsoleOK {
				break
			}
		}
	}
	if pick < 0 {
		return ConsoleSignInFor(browserDir, email, line, hashOf, now)
	}
	p, err := ClaudeProfileFor(browserDir, pick)
	if err != nil {
		return ClaudeProfile{}, err
	}
	if err := ClaudeConsoleBilling(p.Dir); err != nil {
		return ClaudeProfile{}, err
	}
	r := readReader(p.Dir)
	r.SignInAt = now.UTC().Truncate(time.Second)
	writeReader(p.Dir, r)
	p.ClaudeReader, p.InUse = r, true
	return p, nil
}

// OpenClaudeUsageSlot is OpenClaudeUsage for profile number slot (the
// claude-web usage command).
func OpenClaudeUsageSlot(browserDir string, slot int, now time.Time) (ClaudeProfile, error) {
	p, err := ClaudeProfileFor(browserDir, slot)
	if err != nil {
		return ClaudeProfile{}, err
	}
	return openUsage(p, now, false)
}

// openUsage opens p's usage window and records it as a window opened, so
// the app reads it while it is open. With console, the Console's sign-in
// comes first: the caller asks for it when no machine has the account's
// Console (a sign-in anywhere counts), not whenever this profile lacks one.
func openUsage(p ClaudeProfile, now time.Time, console bool) (ClaudeProfile, error) {
	if err := ClaudeWebUsage(p.Dir, p.Email, p.Slot, false, console); err != nil {
		return ClaudeProfile{}, err
	}
	r := readReader(p.Dir)
	r.SignInAt = now.UTC().Truncate(time.Second)
	writeReader(p.Dir, r)
	p.ClaudeReader, p.InUse = r, true
	return p, nil
}

// SignInClaudeProfile opens profile number slot's sign-in window again (a
// window already open gets the page as a new tab, and comes to the front).
// passkeys asks for a window that offers passkeys whatever the machine.
func SignInClaudeProfile(browserDir string, slot int, passkeys bool) error {
	p, err := ClaudeProfileFor(browserDir, slot)
	if err != nil {
		return err
	}
	email := p.Email
	if email == "" {
		email = p.Wanted
	}
	return openSignIn(p, email, SignInLine{}, time.Now(), passkeys)
}

// RemoveClaudeProfile deletes profile number slot, and with it the sign-in,
// and says, for the accounts and organisations it read, that it reads them
// no more.
func RemoveClaudeProfile(browserDir, outDir string, slot int, now time.Time) error {
	p, err := ClaudeProfileFor(browserDir, slot)
	if err != nil {
		return err
	}
	if p.InUse {
		return errors.New("close its browser window first")
	}
	if err := os.RemoveAll(p.Dir); err != nil {
		return errors.New("could not remove the browser profile folder")
	}
	still := readByOthers(browserDir)
	if p.AccountUUID != "" && !still[p.AccountUUID] {
		markReadings(outDir, p.AccountUUID, nil, ReaderRemoved, now)
	}
	return nil
}

// readByOthers is the accounts the remaining profiles read.
func readByOthers(browserDir string) map[string]bool {
	out := map[string]bool{}
	for _, p := range ClaudeProfiles(browserDir) {
		if p.AccountUUID != "" {
			out[p.AccountUUID] = true
		}
	}
	return out
}

func readReader(dir string) ClaudeReader {
	var r ClaudeReader
	if b, err := os.ReadFile(filepath.Join(dir, readerFile)); err == nil && len(b) < 64<<10 {
		json.Unmarshal(b, &r)
	}
	return r
}

func writeReader(dir string, r ClaudeReader) {
	if b, err := json.Marshal(r); err == nil {
		writeAtomic(filepath.Join(dir, readerFile), append(b, '\n'))
	}
}

// markReadings records an attempt's outcome on the kept readings of account
// (all its organisations, or only those in orgs), without changing what
// they found.
func markReadings(outDir, account string, orgs []string, state string, at time.Time) {
	only := map[string]bool{}
	for _, o := range orgs {
		only[o] = true
	}
	files, _ := filepath.Glob(filepath.Join(outDir, "*.json"))
	for _, f := range files {
		r := readClaudeWebFile(f)
		if r == nil || r.AccountUUID != account || (len(only) > 0 && !only[r.OrgUUID]) {
			continue
		}
		r.Reader, r.AttemptAt = state, at.UTC().Truncate(time.Second)
		if b, err := json.Marshal(r); err == nil {
			writeAtomic(f, append(b, '\n'))
		}
	}
}

// RefreshClaudeWeb reads one profile now: every organisation of its account
// to a file in outDir, and the outcome to the profile's own record.
func RefreshClaudeWeb(ctx context.Context, profile, outDir string, now time.Time) ([]ClaudeWebReading, error) {
	if readReader(profile).ConsoleOnly {
		return refreshClaudeWeb(ctx, profile, outDir, now, visitConsoleOnly, true)
	}
	return refreshClaudeWeb(ctx, profile, outDir, now, visitClaudeSite, true)
}

// refreshClaudeWeb is a reading by visit; failures (other than "nothing was
// tried") are recorded on the profile only when record.
func refreshClaudeWeb(ctx context.Context, profile, outDir string, now time.Time,
	visit func(context.Context, string) (*claudeSite, error), record bool) ([]ClaudeWebReading, error) {
	prev := readReader(profile)
	site, err := visit(ctx, profile)
	at := now.UTC().Truncate(time.Second)
	r := prev
	r.AttemptAt = at
	switch {
	case errors.Is(err, ErrNoWebSignIn), errors.Is(err, ErrNoBrowser), errors.Is(err, ErrWebWindowOpen), errors.Is(err, ErrWebBusy),
		errors.Is(err, ErrWebNotYet):
		return nil, err // nothing was tried
	case err != nil && !record:
		return nil, err
	case errors.Is(err, ErrWebSignedOut):
		r.State, r.Error = ReaderSignedOut, ""
		writeReader(profile, r)
		if prev.AccountUUID != "" {
			markReadings(outDir, prev.AccountUUID, prev.Orgs, ReaderSignedOut, at)
		}
		return nil, err
	case err != nil:
		r.State, r.Error = "error", err.Error()
		writeReader(profile, r)
		return nil, err
	}
	// What the profile's Console session said, whoever's account it is.
	writeConsoleReadings(outDir, site.console)
	if site.console != nil {
		r.ConsoleReadAt = at
	}
	if prev.ConsoleOnly {
		r.State, r.Error, r.ReadAt, r.Console = ReaderOK, "", at, sessionState(site.console)
		writeReader(profile, r)
		return nil, nil
	}
	out, orgs, err := writeSiteReadings(outDir, site, at)
	if err != nil {
		return nil, err
	}
	// What this profile read before and reads no more: another account
	// signed in here, or an organisation the account has left.
	if prev.AccountUUID != "" && prev.AccountUUID != site.account {
		markReadings(outDir, prev.AccountUUID, prev.Orgs, ReaderRemoved, at)
	} else if gone := missing(prev.Orgs, orgs); len(gone) > 0 {
		markReadings(outDir, site.account, gone, ReaderRemoved, at)
	}
	r = ClaudeReader{AccountUUID: site.account, Email: site.email, Orgs: orgs, State: ReaderOK, AttemptAt: at, ReadAt: at, For: prev.For,
		UsageQuery: prev.UsageQuery, Console: consoleState(out), ConsoleReadAt: r.ConsoleReadAt}
	if s := sessionState(site.console); s != "" {
		// The session's own answer, whoever's credit it holds: a profile
		// signed in to the Console is asked again at its next reading.
		r.Console = s
	}
	if site.query != "" {
		r.UsageQuery = site.query
	}
	writeReader(profile, r)
	return out, nil
}

// writeSiteReadings keeps, in outDir, a reading of each of site's
// organisations made at at: what it found, the last credit and Console
// answer standing where this reading had none.
func writeSiteReadings(outDir string, site *claudeSite, at time.Time) ([]ClaudeWebReading, []string, error) {
	var out []ClaudeWebReading
	var orgs []string
	for _, page := range site.pages {
		resets, ok := ClaudeWebResets(page.body, at)
		if !ok {
			continue
		}
		file := claudeWebFile(outDir, site.account, page.org)
		before := readClaudeWebFile(file)
		reading := ClaudeWebReading{Schema: 1, AccountUUID: site.account, Email: site.email, OrgUUID: page.org, ObservedAt: at,
			Resets: keepZeroKinds(before, resets, at), Reader: ReaderOK, AttemptAt: at, Credit: ClaudeWebCredit(page.credit), Console: page.console}
		if page.credit == nil && before != nil {
			// The billing request failed: the last credit stands.
			reading.Credit = before.Credit
		}
		if page.console == nil && before != nil && reading.Credit != nil {
			// The Console was not asked or did not answer: its last answer
			// stands (the page shows how old it is).
			reading.Console = before.Console
		}
		b, err := json.Marshal(reading)
		if err != nil {
			return nil, nil, errors.New("the Claude website reading could not be encoded")
		}
		if err := writeAtomic(file, append(b, '\n')); err != nil {
			return nil, nil, errors.New("could not write the Claude website reading")
		}
		out = append(out, reading)
		orgs = append(orgs, page.org)
	}
	return out, orgs, nil
}

func missing(was, now []string) []string {
	have := map[string]bool{}
	for _, o := range now {
		have[o] = true
	}
	var out []string
	for _, o := range was {
		if !have[o] {
			out = append(out, o)
		}
	}
	return out
}

// due reports whether profile p should be read at now.
func (p ClaudeProfile) due(now time.Time) bool {
	if p.InUse {
		return false
	}
	if p.AttemptAt.IsZero() || p.AttemptAt.After(now) || p.SignInAt.After(p.AttemptAt) {
		return true
	}
	wait := ClaudeWebEvery
	if p.State == "error" {
		wait = claudeWebRetry
	}
	return now.Sub(p.AttemptAt) >= wait
}

// RefreshClaudeWebAll reads every profile that is due, longest-waiting
// first, one at a time, while ctx leaves time for another. The rest wait for
// the next round. It returns nil when every reading worked, else one line
// naming each that did not.
func RefreshClaudeWebAll(ctx context.Context, browserDir, outDir string, now time.Time) error {
	profiles := ClaudeProfiles(browserDir)
	if len(profiles) == 0 {
		return ErrNoWebSignIn
	}
	sort.SliceStable(profiles, func(i, j int) bool { return profiles[i].AttemptAt.Before(profiles[j].AttemptAt) })
	var failed []string
	ran := false
	for _, p := range profiles {
		if !p.due(now) {
			continue
		}
		ran = true
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < claudeWebLeave {
			break
		}
		one, cancel := context.WithTimeout(ctx, claudeWebEach)
		_, err := RefreshClaudeWeb(one, p.Dir, outDir, now)
		cancel()
		if err == nil || errors.Is(err, ErrWebWindowOpen) || errors.Is(err, ErrWebBusy) {
			continue
		}
		who := p.Email
		if who == "" {
			who = "not signed in yet"
			if p.Wanted != "" {
				who += ", for " + p.Wanted
			}
		}
		if errors.Is(err, ErrWebSignedOut) {
			failed = append(failed, fmt.Sprintf("#%d (%s) signed out", p.Slot, who))
			continue
		}
		failed = append(failed, fmt.Sprintf("#%d (%s): %v", p.Slot, who, err))
	}
	if len(failed) > 0 {
		return errors.New(strings.Join(failed, "; "))
	}
	if !ran {
		return ErrNothingDue
	}
	return nil
}
