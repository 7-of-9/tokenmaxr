package accountusage

// Claude's limit resets, read from the Claude website's own usage page
// (owner direction 2026-12-03: "have the collector load the settings page in
// the browser", hidden, and no browser extension).
//
// Anthropic lists an account's unused limit resets only to a signed-in
// browser: the website's usage address refuses Claude Code's sign-in, and
// the address Claude Code may use answers "not eligible on this surface".
// So the collector keeps browser profiles of its own (Chrome, else Edge),
// one per Claude account, since a browser profile is signed in to one
// account at a time (claude_web_profiles.go). The owner signs each in to
// claude.ai once. About once an hour each profile's browser is started with
// no visible window, Settings > Usage is opened, and the reset list the
// page loads is kept, for each organisation the account belongs to (the
// request the page makes when the organisation is switched). Nothing is
// clicked; a reset is never used. Any machine of the fleet may hold any of
// the profiles: the server keeps the newest reading of each account.
//
// The collector never reads the sign-in itself (cookies stay inside the
// browser's own profile) and never touches the owner's everyday browser.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrNoWebSignIn: the owner has not set up the website reading here.
	ErrNoWebSignIn = errors.New("no Claude website sign-in set up")
	// ErrWebSignedOut: the collector's browser is signed out of claude.ai.
	ErrWebSignedOut = errors.New("signed out of claude.ai")
	// ErrWebWindowOpen: the sign-in window is still open on the profile.
	ErrWebWindowOpen = errors.New("the Claude sign-in window is still open: close it, then the reading can run")
	// ErrNoBrowser: neither Chrome nor Edge is installed.
	ErrNoBrowser = errors.New("no Chrome or Edge found for the Claude website reading")
)

// claudeWebBase is the Claude website. Tests point it at a local server.
var claudeWebBase = "https://claude.ai"

var claudeWebUsagePath = regexp.MustCompile(`^/api/organizations/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})/usage$`)

// ClaudeReset is the unused limit resets of one kind that an account holds.
type ClaudeReset struct {
	// Kind is what a reset refills, as the website names it: "Fable",
	// "Weekly", "5-hour", "Full".
	Kind  string `json:"kind"`
	Count int    `json:"count"`
	// ExpiresAt is when the first of them expires.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// ZeroSince is set on a kind kept only to say that none is left.
	ZeroSince *time.Time `json:"zeroSince,omitempty"`
}

// ClaudeWebReading is one organisation's reading of the usage page, as
// kept on disk.
type ClaudeWebReading struct {
	Schema      int    `json:"schema"`
	AccountUUID string `json:"accountUuid"`
	Email       string `json:"email,omitempty"`
	OrgUUID     string `json:"organizationUuid"`
	// ObservedAt is the last reading that worked; Resets is what it found.
	ObservedAt time.Time     `json:"observedAt"`
	Resets     []ClaudeReset `json:"resets"`
	// Reader is how the last attempt went: ReaderOK, ReaderSignedOut, or
	// ReaderRemoved (the profile was removed, or no longer reads this
	// account or organisation), at AttemptAt.
	Reader    string    `json:"reader,omitempty"`
	AttemptAt time.Time `json:"attemptAt,omitzero"`
	// Credit is the plan's monthly API credit, as claude.ai's billing page
	// shows it; nil when the organisation has none.
	Credit *ClaudeCredit `json:"credit,omitempty"`
	// Console is what the Console says is left of it, or that the profile is
	// not signed in to the Console (claude_console.go); nil when never asked.
	Console *ClaudeConsoleCredit `json:"console,omitempty"`
}

// ClaudeCredit is the API credit a Claude plan grants each month to the
// Console organisation linked to it, as claude.ai's billing page shows it
// (owner report 2026-12-05: "Billing has got the monthly credit dollar
// amount ... $200. Why doesn't that show in the UI?"): the amount, and when
// the next one is granted. What is left of it is kept by the Console, not
// claude.ai (ClaudeConsoleCredit).
type ClaudeCredit struct {
	// Monthly is the amount in the currency's minor units (cents).
	Monthly     int64      `json:"monthly"`
	Currency    string     `json:"currency"`
	NextGrantAt *time.Time `json:"nextGrantAt,omitempty"`
}

// claudeCreditPath is what claude.ai's billing page asks for the linked
// Console organisation and its monthly credit, for one organisation.
const claudeCreditPath = "/api/quirky-lollipop/link-state"

// ClaudeWebCredit reads the billing page's answer: the monthly credit of a
// linked Console organisation; nil when there is none or the answer is not
// understood.
func ClaudeWebCredit(body []byte) *ClaudeCredit {
	var v struct {
		Status      string  `json:"status"`
		MonthlyUSD  *string `json:"monthly_credit_usd"`
		NextGrantAt *string `json:"next_grant_at"`
	}
	if json.Unmarshal(body, &v) != nil || v.Status != "linked" || v.MonthlyUSD == nil {
		return nil
	}
	usd, err := strconv.ParseFloat(strings.TrimSpace(*v.MonthlyUSD), 64)
	if err != nil || usd <= 0 || usd > 1_000_000 {
		return nil
	}
	c := &ClaudeCredit{Monthly: int64(math.Round(usd * 100)), Currency: "USD"}
	if v.NextGrantAt != nil {
		if t, err := time.Parse(time.RFC3339, *v.NextGrantAt); err == nil {
			t = t.UTC()
			c.NextGrantAt = &t
		}
	}
	return c
}

// How a reader's last attempt went.
const (
	ReaderOK        = "ok"
	ReaderSignedOut = "signed-out"
	ReaderRemoved   = "removed"
)

// LastSeen is the later of the last reading and the last attempt.
func (r ClaudeWebReading) LastSeen() time.Time {
	if r.AttemptAt.After(r.ObservedAt) {
		return r.AttemptAt
	}
	return r.ObservedAt
}

// claudeZeroKeep is how long a kind the website no longer lists is still
// reported as none left, so the server's last count is replaced.
const claudeZeroKeep = 24 * time.Hour

// browserCandidates lists where Chrome, then Edge, are installed.
var browserCandidates = func() []string {
	switch runtime.GOOS {
	case "windows":
		var out []string
		for _, app := range []string{`Google\Chrome\Application\chrome.exe`, `Microsoft\Edge\Application\msedge.exe`} {
			for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
				if dir := os.Getenv(env); dir != "" {
					out = append(out, filepath.Join(dir, app))
				}
			}
		}
		return out
	case "darwin":
		return []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	}
	return []string{"/usr/bin/google-chrome", "/usr/bin/chromium", "/usr/bin/microsoft-edge"}
}

// browserFile records, inside a profile, which browser made it: a profile
// is only ever opened again with that browser.
const browserFile = "tokenmaxr-browser.txt"

// FindBrowser returns the browser for profile: the one that made it when it
// is still installed, else Chrome, else Edge; "" when there is none.
func FindBrowser(profile string) string {
	if b, err := os.ReadFile(filepath.Join(profile, browserFile)); err == nil {
		if exe := strings.TrimSpace(string(b)); exe != "" {
			if _, err := os.Stat(exe); err == nil {
				return exe
			}
		}
	}
	for _, exe := range browserCandidates() {
		if _, err := os.Stat(exe); err == nil {
			return exe
		}
	}
	return ""
}

// ClaudeWebSetUp reports whether the owner has opened the sign-in window
// for profile at least once.
func ClaudeWebSetUp(profile string) bool {
	_, err := os.Stat(filepath.Join(profile, browserFile))
	return err == nil
}

// signInWindow is where the sign-in window opens: on the main screen,
// whatever the profile remembers. A hidden reading's window is placed off
// every screen, and the browser keeps the last window's place in the
// profile, so without this the next sign-in window opens off screen too
// (seen 2026-12-03: 30 pixels of it showed).
var signInWindow = []string{"--window-position=120,80", "--window-size=1180,900"}

// ClaudeWebLogin opens an ordinary, visible browser window in the
// collector's own profile, on a page that says which account to sign in as
// (email; "" for any) with a link to the Claude sign-in page, and returns at
// once. The owner signs in there; the app then takes the window to the
// usage page and reads it (claude_web_window.go). Nothing is attached to its
// pages before the sign-in is done, so nothing sees what is typed.
// On a machine that cannot use a phone's passkey the window offers none
// (passkeys.go), unless passkeys asks for them.
func ClaudeWebLogin(profile, email string, slot int, passkeys bool) error {
	return claudeWebWindow(profile, passkeys, false, func(note passkeyNote) (string, error) {
		page := filepath.Join(profile, signInPageFile)
		if err := os.WriteFile(page, []byte(signInPage(email, slot, note)), 0o600); err != nil {
			return "", errors.New("could not write to the browser profile folder")
		}
		return fileURL(page), nil
	})
}

// ClaudeWebUsage opens an ordinary, visible browser window in profile on
// claude.ai's usage page, the page the hidden reading reads, for the owner
// to see it for himself (owner direction 2026-12-05: "have the profile pop
// up ... bring me directly to the settings page so I can eyeball myself
// manually"). Like the sign-in window, the app reads it while it is open.
// With console (what is left of the plan's API credit is not known, as no
// machine is signed in to the Console for the account; claude_console.go),
// the collector's Console sign-in page, for email and profile number slot,
// comes first; a window already open on the profile gets only that page, in
// front (claudeWebWindow).
func ClaudeWebUsage(profile, email string, slot int, passkeys, console bool) error {
	usage := func(passkeyNote) (string, error) { return claudeWebBase + "/settings/usage", nil }
	if !console {
		return claudeWebWindow(profile, passkeys, false, usage)
	}
	front, err := writeConsolePage(profile, email, slot, true)
	if err != nil {
		return err
	}
	return claudeWebWindow(profile, passkeys, true, usage, front)
}

// ClaudeConsoleWindow opens an ordinary, visible browser window in profile on
// the collector's Console sign-in page only: a profile opened for the Console
// sign-in of an account another machine reads (ClaudeReader.ConsoleOnly). The
// app reads its Console tab once it is past the sign-in pages.
func ClaudeConsoleWindow(profile, email string, slot int) error {
	return claudeWebWindow(profile, false, true, func(passkeyNote) (string, error) {
		return writeConsolePage(profile, email, slot, false)
	})
}

// ClaudeConsoleBilling opens an ordinary, visible browser window in profile
// on the Console's billing page, where its promotional credits say what is
// left of the plan's API credit; a window already open on the profile gets
// it as a tab in front. The app reads the Console in it like any Console tab
// past the sign-in pages (claude_console.go).
func ClaudeConsoleBilling(profile string) error {
	return claudeWebWindow(profile, false, true, func(passkeyNote) (string, error) {
		return claudeConsoleBilling(), nil
	})
}

// writeConsolePage writes profile's Console sign-in page (consoleSignInPage)
// and gives its address.
func writeConsolePage(profile, email string, slot int, here bool) (string, error) {
	page := filepath.Join(profile, consolePageFile)
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return "", errors.New("could not create the browser profile folder")
	}
	if err := os.WriteFile(page, []byte(consoleSignInPage(email, slot, here)), 0o600); err != nil {
		return "", errors.New("could not write to the browser profile folder")
	}
	return fileURL(page), nil
}

// claudeWebWindow opens a visible window of profile on the address page
// gives (passed what the window may say about passkeys), after a tab on each
// of first, and returns at once. With intoOpen, a window already open on the
// profile gets only the tabs in front (first, else page's), as tabs in that
// window, in front, and the Console sign-in tabs it was given before are
// closed (owner report 2026-12-07: a second click left the Console's bare
// sign-in form in a window beside the page that says what it is for).
func claudeWebWindow(profile string, passkeys, intoOpen bool, page func(passkeyNote) (string, error), first ...string) error {
	exe := FindBrowser(profile)
	if exe == "" {
		return ErrNoBrowser
	}
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return errors.New("could not create the browser profile folder")
	}
	if err := os.WriteFile(filepath.Join(profile, browserFile), []byte(exe+"\n"), 0o600); err != nil {
		return errors.New("could not write to the browser profile folder")
	}
	// A hidden reading in progress finishes first, and one left running by
	// a collector that was stopped is ended: either would take this window
	// over, out of sight. A window already open gets the page as a new tab.
	free, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	freeProfile(free, profile)
	cancel()
	// The owner's own window, if one is open: it keeps its switches. One
	// opened before collector 0.4.44 has no debugging port, so the app could
	// not read it while it stays open (owner report 2026-12-05: on another machine an
	// account went unread for seven hours behind such a window): it is
	// closed as its close box would close it, and opened again with one.
	open := profileInUse(profile)
	if open && !windowHasPort(profile) && closeBrowserWindows(profile) {
		for i := 0; i < 80 && profileInUse(profile); i++ {
			time.Sleep(125 * time.Millisecond)
		}
		open = profileInUse(profile)
	}
	hide, note := passkeyPlan(passkeys, phonePasskeys(), open, open && windowHidesPasskeys(profile))
	addr, err := page(note)
	if err != nil {
		return err
	}
	if !open {
		notePasskeys(profile, hide)
		// The port file left by an earlier browser names a port that is
		// closed now; this window writes its own.
		os.Remove(filepath.Join(profile, devToolsPortFile))
	}
	args := windowArgs(profile, addr, hide, first)
	var stale, front []string
	if intoOpen && open {
		front = first
		if len(front) == 0 {
			front = []string{addr}
		}
		stale = staleSignInTabs(profile, front)
		args = append([]string{"--user-data-dir=" + profile}, front...)
	}
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		return errors.New("could not start the browser")
	}
	go cmd.Wait()
	if len(stale) > 0 {
		closeWhenReplaced(profile, stale, front)
	}
	return nil
}

// closeWhenReplaced closes the tabs stale of the window open on profile once
// a tab that is not one of them is up on one of the pages put in front
// (front), or on the collector's Console sign-in page (so the window never
// loses its last tab; before, only that page counted, and a second click on
// an account's API figure left two billing tabs), waiting a few seconds at
// most; it returns only then, as a dashboard link is handled by a process
// that ends when it returns.
func closeWhenReplaced(profile string, stale, front []string) {
	old, want := map[string]bool{}, map[string]bool{}
	for _, id := range stale {
		old[id] = true
	}
	for _, f := range front {
		want[f] = true
	}
	for wait := time.Now().Add(6 * time.Second); time.Now().Before(wait); time.Sleep(150 * time.Millisecond) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		tabs, err := openWindowTabs(ctx, profile)
		cancel()
		for _, t := range tabs {
			if err == nil && t.Type == "page" && !old[t.ID] && (want[t.URL] || strings.HasSuffix(t.URL, "/"+consolePageFile)) {
				for _, id := range stale {
					closeTab(profile, id)
				}
				return
			}
		}
	}
}

// staleSignInTabs is the ids of the tabs of the window open on profile that
// a new set of tabs in front (front) replaces: copies of them, the
// collector's Console sign-in page, and tabs on the Console's sign-in pages.
func staleSignInTabs(profile string, front []string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tabs, err := openWindowTabs(ctx, profile)
	if err != nil {
		return nil
	}
	same := map[string]bool{}
	for _, f := range front {
		same[f] = true
	}
	var out []string
	for _, t := range tabs {
		if t.Type == "page" && (same[t.URL] || strings.HasSuffix(t.URL, "/"+consolePageFile) || consoleSignInTab(t.URL)) {
			out = append(out, t.ID)
		}
	}
	return out
}

// consoleSignInTab reports whether raw is one of the Console's sign-in pages.
func consoleSignInTab(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme+"://"+u.Host != claudeConsoleBase {
		return false
	}
	for _, p := range signInPaths {
		if strings.HasPrefix(u.Path, p) {
			return true
		}
	}
	return false
}

// windowArgs is signInArgs with a tab on each of first before page's: Chrome
// shows the first tab of a new window, so a Console sign-in comes first.
func windowArgs(profile, page string, hide bool, first []string) []string {
	args := signInArgs(profile, page, hide)
	if len(first) == 0 {
		return args
	}
	return append(append(args[:len(args)-1:len(args)-1], first...), page)
}

// signInArgs is the sign-in window's command line: an ordinary window of
// profile on page, without the passkey interface when hide.
func signInArgs(profile, page string, hide bool) []string {
	// The local debugging port (0: the browser picks a free one and writes
	// it to the profile) lets the app see when the sign-in is done and read
	// the usage in this window (claude_web_window.go).
	args := append([]string{"--remote-debugging-port=0", "--user-data-dir=" + profile, "--no-first-run", "--no-default-browser-check", "--new-window"}, signInWindow...)
	if hide {
		args = append(args, hidePasskeysArg)
	}
	return append(args, page)
}

// fileURL is path as a file: address.
func fileURL(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

type claudeGrant struct {
	Label      string   `json:"label"`
	Type       string   `json:"type"`
	ResetsLeft *int     `json:"resets_left"`
	EndsAt     *string  `json:"ends_at"`
	Paused     bool     `json:"paused"`
	Clears     []string `json:"clears"`
}

// claudeResetKind names what a grant refills, as the website does. A Fable
// reset refills the Fable allowance and not the whole week (the website's
// own test); the rest follow the grant's type, or what it clears.
func claudeResetKind(g claudeGrant) string {
	clears := map[string]bool{}
	for _, c := range g.Clears {
		clears[c] = true
	}
	if clears["seven_day_overage_included"] && !clears["seven_day"] {
		return "Fable"
	}
	switch strings.ToLower(strings.TrimSpace(g.Type)) {
	case "weekly":
		return "Weekly"
	case "full":
		return "Full"
	case "session":
		return "5-hour"
	}
	switch {
	case clears["seven_day"] && clears["five_hour"]:
		return "Full"
	case clears["seven_day"]:
		return "Weekly"
	case clears["five_hour"]:
		return "5-hour"
	}
	if label := strings.TrimSpace(g.Label); label != "" && len(label) <= 40 && !strings.ContainsAny(label, "@\r\n") {
		return label
	}
	return "Limit"
}

// ClaudeWebResets turns the usage page's answer into the resets held, one
// entry per kind, sorted by kind. ok is false when body is not a usage
// answer, or says the resets could not be looked up just now: the last
// reading then stands.
func ClaudeWebResets(body []byte, now time.Time) (resets []ClaudeReset, ok bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return nil, false
	}
	raw, has := fields["cedar_ember"]
	if !has {
		return nil, false
	}
	var block *struct {
		IneligibleReason *string       `json:"ineligible_reason"`
		Grants           []claudeGrant `json:"grants"`
	}
	if json.Unmarshal(raw, &block) != nil {
		return nil, false
	}
	if block == nil {
		// Not asked for: the usage page makes a second request (?via=plan,
		// 2026-12-05) whose answer has the block as null while the reset
		// list is full (owner report 2026-12-05: an account with 1 weekly
		// and 2 full resets showed "no resets" for hours). None held is an
		// empty grants list, never null.
		return nil, false
	}
	if block.IneligibleReason != nil && *block.IneligibleReason == "unavailable" {
		return nil, false
	}
	byKind := map[string]*ClaudeReset{}
	for _, g := range block.Grants {
		// A paused grant cannot be used, and an expired one is gone.
		if g.ResetsLeft == nil || *g.ResetsLeft <= 0 || g.Paused {
			continue
		}
		var ends *time.Time
		if g.EndsAt != nil {
			if t, err := time.Parse(time.RFC3339Nano, *g.EndsAt); err == nil {
				t = t.UTC()
				if !t.After(now) {
					continue
				}
				ends = &t
			}
		}
		kind := claudeResetKind(g)
		held := byKind[kind]
		if held == nil {
			held = &ClaudeReset{Kind: kind}
			byKind[kind] = held
		}
		held.Count = min(held.Count+*g.ResetsLeft, 999)
		if ends != nil && (held.ExpiresAt == nil || ends.Before(*held.ExpiresAt)) {
			held.ExpiresAt = ends
		}
	}
	resets = make([]ClaudeReset, 0, len(byKind))
	for _, held := range byKind {
		resets = append(resets, *held)
	}
	sort.Slice(resets, func(i, j int) bool { return resets[i].Kind < resets[j].Kind })
	return resets, true
}

// keepZeroKinds adds the kinds the last reading held that the website no
// longer lists (used or expired) as none left, for claudeZeroKeep.
func keepZeroKinds(prev *ClaudeWebReading, resets []ClaudeReset, now time.Time) []ClaudeReset {
	if prev == nil {
		return resets
	}
	listed := map[string]bool{}
	for _, r := range resets {
		listed[r.Kind] = true
	}
	for _, p := range prev.Resets {
		if listed[p.Kind] {
			continue
		}
		since := now
		if p.ZeroSince != nil {
			since = *p.ZeroSince
		}
		if now.Sub(since) >= claudeZeroKeep {
			continue
		}
		resets = append(resets, ClaudeReset{Kind: p.Kind, ZeroSince: &since})
	}
	sort.Slice(resets, func(i, j int) bool { return resets[i].Kind < resets[j].Kind })
	return resets
}

func claudeWebFile(dir, account, org string) string {
	sum := sha256.Sum256([]byte(account + "|" + org))
	return filepath.Join(dir, hex.EncodeToString(sum[:8])+".json")
}

func readClaudeWebFile(path string) *ClaudeWebReading {
	info, err := os.Stat(path)
	if err != nil || info.Size() > 1<<20 {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var r ClaudeWebReading
	if json.Unmarshal(b, &r) != nil || r.Schema != 1 || r.AccountUUID == "" || r.OrgUUID == "" || r.ObservedAt.IsZero() {
		return nil
	}
	return &r
}

// ReadClaudeWeb returns every reading kept in dir.
func ReadClaudeWeb(dir string) []ClaudeWebReading {
	if dir == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var out []ClaudeWebReading
	for _, f := range files {
		if r := readClaudeWebFile(f); r != nil {
			out = append(out, *r)
		}
	}
	return out
}

// accountIn finds the signed-in account in the website's account record:
// the first object that carries both an email address and a uuid.
func accountIn(v any) (uuid, email string) {
	switch t := v.(type) {
	case map[string]any:
		u, _ := t["uuid"].(string)
		e, _ := t["email_address"].(string)
		if u != "" && strings.Contains(e, "@") {
			return u, e
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if u, e := accountIn(t[k]); u != "" {
				return u, e
			}
		}
	case []any:
		for _, x := range t {
			if u, e := accountIn(x); u != "" {
				return u, e
			}
		}
	}
	return "", ""
}

// claudeSite is what one visit to the usage page found: whose account it
// is, and the usage answer of each of its organisations.
type claudeSite struct {
	account, email string
	pages          []claudeOrgPage
	// query is what the usage page put on its usage request
	// ("cedar_ember=1&skip_spend=1"), for a later reading that asks itself.
	query string
	// console is the profile's Console session's answer, when it was asked
	// (claude_console.go).
	console *consoleSession
}

// claudeUsageQuery asks the usage request for the reset list, as the usage
// page did on 2026-12-05: without it the answer's cedar_ember is null. A
// reading that has seen the page's own query uses that instead.
const claudeUsageQuery = "cedar_ember=1&skip_spend=1"

type claudeOrgPage struct {
	org  string
	body []byte
	// credit is the billing page's answer for the organisation (nil when
	// it could not be read).
	credit []byte
	// console is what the Console says is left of that credit (nil when it
	// was not asked or did not answer; claude_console.go).
	console *ClaudeConsoleCredit
}

// maxClaudeOrgs bounds the organisations read for one account.
const maxClaudeOrgs = 10

// visitClaudeSite opens the Claude usage page in one of the collector's
// browser profiles, with no visible window, and returns the answers. The
// browser is closed again before it returns.
func visitClaudeSite(ctx context.Context, profile string) (*claudeSite, error) {
	base, err := url.Parse(claudeWebBase)
	if err != nil {
		return nil, errors.New("Claude website address is not valid")
	}
	wanted := readReader(profile).Console == ConsoleOK
	return hiddenVisit(ctx, profile, func(conn *cdpConn) (*claudeSite, error) {
		site, err := readUsagePage(ctx, conn, base, true)
		if err == nil && site != nil {
			// What is left of the plan's API credit, from the Console.
			consoleHidden(ctx, conn, site, wanted, time.Now())
		}
		return site, err
	})
}

// visitConsoleOnly reads, with no visible window, the Console session of a
// profile opened for a Console sign-in only (ClaudeReader.ConsoleOnly).
func visitConsoleOnly(ctx context.Context, profile string) (*claudeSite, error) {
	return hiddenVisit(ctx, profile, func(conn *cdpConn) (*claudeSite, error) {
		site := &claudeSite{}
		consoleHidden(ctx, conn, site, true, time.Now())
		if site.console == nil {
			return nil, errors.New("the Console did not answer")
		}
		return site, nil
	})
}

// hiddenVisit starts the browser on profile with no visible window, hands
// its first page to read, and closes the browser again before it returns.
func hiddenVisit(ctx context.Context, profile string, read func(*cdpConn) (*claudeSite, error)) (*claudeSite, error) {
	if !ClaudeWebSetUp(profile) {
		return nil, ErrNoWebSignIn
	}
	exe := FindBrowser(profile)
	if exe == "" {
		return nil, ErrNoBrowser
	}
	// Starting a browser on a profile that is open hands the page to the
	// open window: the reading waits until the sign-in window is closed.
	// A hidden reading of ours left running is stopped first.
	if err := freeProfile(ctx, profile); err != nil {
		return nil, err
	}
	portFile := filepath.Join(profile, devToolsPortFile)
	os.Remove(portFile)
	// Port 0: the browser picks a free local port and writes it to its
	// profile. The window is placed off every screen and, on Windows,
	// never shown at all.
	// The three background switches keep a page that is never shown from
	// being slowed down or put to sleep while it loads.
	cmd := exec.Command(exe, "--remote-debugging-port=0", "--user-data-dir="+profile, "--no-first-run", "--no-default-browser-check",
		"--disable-backgrounding-occluded-windows", "--disable-renderer-backgrounding", "--disable-background-timer-throttling",
		"--window-position=-32000,-32000", "--window-size=1280,900", "about:blank")
	hideCommand(cmd)
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, errors.New("could not start the browser for the Claude website reading")
	}
	// The browser ends with this process (Windows), and is otherwise
	// recognised and stopped by the next reading if this one is cut short.
	release := bindToCollector(cmd.Process)
	writeReaderPid(profile, cmd.Process.Pid, exe, started)
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited); clearReaderPid(profile); release() }()
	var conn *cdpConn
	defer func() {
		if conn != nil {
			closing, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			conn.call(closing, "Browser.close", nil)
			cancel()
			conn.ws.close()
		}
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
			<-exited
		}
	}()

	port := ""
	for port == "" {
		if b, err := os.ReadFile(portFile); err == nil {
			if line, _, _ := strings.Cut(string(b), "\n"); strings.TrimSpace(line) != "" {
				port = strings.TrimSpace(line)
				break
			}
		}
		select {
		case <-exited:
			// A second start of a profile already open hands over to the
			// open window and ends: the sign-in window is still open.
			return nil, ErrWebWindowOpen
		case <-ctx.Done():
			return nil, errors.New("the browser did not start in time")
		case <-time.After(150 * time.Millisecond):
		}
	}
	target, err := firstPage(ctx, port)
	if err != nil {
		return nil, err
	}
	ws, err := wsDial(ctx, target)
	if err != nil {
		return nil, err
	}
	conn = &cdpConn{ws: ws}
	return read(conn)
}

// readUsagePage takes the page conn is attached to to claude.ai's usage
// page and returns what it found: the usage answer the page asks for, then,
// asked for by the page itself, whose account it is and the usage of its
// other organisations. hidden: the page is the hidden reading's, in a window
// never shown (it is told it has the focus); else the owner's own window.
func readUsagePage(ctx context.Context, conn *cdpConn, base *url.URL, hidden bool) (*claudeSite, error) {
	// The page's usage answers, in the order they finished: the page makes
	// more than one (?cedar_ember=1&skip_spend=1, ?via=plan), and only one
	// carries the reset list.
	type usageAnswer struct{ id, org, url string }
	var seen, done []usageAnswer
	signedOut := false
	leftSite := func(raw string) {
		u, err := url.Parse(raw)
		if err != nil || u.Host != base.Host {
			return
		}
		if strings.HasPrefix(u.Path, "/login") || strings.HasPrefix(u.Path, "/logout") {
			signedOut = true
		}
	}
	conn.onEvent = func(method string, params json.RawMessage) {
		switch method {
		case "Network.responseReceived":
			var p struct {
				RequestID string `json:"requestId"`
				Response  struct {
					URL    string `json:"url"`
					Status int    `json:"status"`
				} `json:"response"`
			}
			if json.Unmarshal(params, &p) != nil || p.Response.Status != http.StatusOK {
				return
			}
			u, err := url.Parse(p.Response.URL)
			if err != nil || u.Host != base.Host {
				return
			}
			if m := claudeWebUsagePath.FindStringSubmatch(u.Path); m != nil && len(seen) < 8 {
				seen = append(seen, usageAnswer{p.RequestID, m[1], p.Response.URL})
			}
		case "Network.loadingFinished":
			var p struct {
				RequestID string `json:"requestId"`
			}
			if json.Unmarshal(params, &p) != nil {
				return
			}
			for _, a := range seen {
				if a.id == p.RequestID {
					done = append(done, a)
				}
			}
		case "Page.frameNavigated":
			var p struct {
				Frame struct {
					ParentID string `json:"parentId"`
					URL      string `json:"url"`
				} `json:"frame"`
			}
			if json.Unmarshal(params, &p) == nil && p.Frame.ParentID == "" {
				leftSite(p.Frame.URL)
			}
		case "Page.navigatedWithinDocument":
			var p struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(params, &p) == nil {
				leftSite(p.URL)
			}
		}
	}
	for _, domain := range []string{"Network.enable", "Page.enable"} {
		if _, err := conn.call(ctx, domain, nil); err != nil {
			return nil, err
		}
	}
	if hidden {
		// The page is told it has the focus, as a page in a window would.
		conn.call(ctx, "Emulation.setFocusEmulationEnabled", map[string]bool{"enabled": true})
	}
	if _, err := conn.call(ctx, "Page.navigate", map[string]string{"url": claudeWebBase + "/settings/usage"}); err != nil {
		return nil, err
	}
	bodyOf := func(id string) []byte {
		raw, err := conn.call(ctx, "Network.getResponseBody", map[string]string{"requestId": id})
		if err != nil {
			return nil
		}
		var got struct {
			Body   string `json:"body"`
			Base64 bool   `json:"base64Encoded"`
		}
		if json.Unmarshal(raw, &got) != nil {
			return nil
		}
		if !got.Base64 {
			return []byte(got.Body)
		}
		b, _ := base64.StdEncoding.DecodeString(got.Body)
		return b
	}
	// Each answer as it finishes, until one holds the reset list.
	tried := 0
	for {
		if err := conn.wait(ctx, func() bool { return len(done) > tried || signedOut }); err != nil {
			if signedOut {
				return nil, ErrWebSignedOut
			}
			if tried > 0 {
				return nil, errors.New("the Claude usage answer carried no reset list")
			}
			return nil, errors.New("the Claude usage page did not load its usage in time" + whereStuck(conn))
		}
		if signedOut && len(done) == tried {
			return nil, ErrWebSignedOut
		}
		for tried < len(done) {
			a := done[tried]
			tried++
			body := bodyOf(a.id)
			if _, ok := ClaudeWebResets(body, time.Now()); !ok {
				continue
			}
			query := ""
			if u, err := url.Parse(a.url); err == nil {
				query = u.RawQuery
			}
			site, err := readAccountPages(ctx, conn, []claudeOrgPage{{org: a.org, body: body}}, query)
			if site != nil {
				site.query = query
			}
			return site, err
		}
	}
}

// readAccountPages asks the page on conn, as the page itself would, whose
// account it is, then the usage of each of the account's organisations
// not in pages (the request the usage page makes when the organisation is
// switched; one with no Claude plan, such as an API organisation, answers
// without a reset list and is left out) and each one's monthly API credit
// (the billing page's own request; a failure leaves the credit out, not the
// reading). query goes on the usage requests, as the page sent its own.
func readAccountPages(ctx context.Context, conn *cdpConn, pages []claudeOrgPage, query string) (*claudeSite, error) {
	return accountPages(func(expression string) (string, error) {
		raw, err := conn.call(ctx, "Runtime.evaluate", map[string]any{"expression": expression, "awaitPromise": true, "returnByValue": true})
		if err != nil {
			return "", err
		}
		var evaluated struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		if json.Unmarshal(raw, &evaluated) != nil {
			return "", errors.New("the browser sent an unreadable answer")
		}
		return evaluated.Result.Value, nil
	}, pages, query)
}

// accountPages is readAccountPages with evaluate running an expression in
// the page and giving back its value.
func accountPages(evaluate func(string) (string, error), pages []claudeOrgPage, query string) (*claudeSite, error) {
	fetch := func(path string) string {
		b, _ := json.Marshal(path)
		return `fetch(` + string(b) + `, {credentials: 'include', headers: {accept: 'application/json'}}).then(r => r.ok ? r.text() : '').catch(() => '')`
	}
	value, err := evaluate(fetch("/api/account"))
	if err != nil {
		return nil, err
	}
	var record any
	if json.Unmarshal([]byte(value), &record) != nil {
		return nil, errors.New("the Claude website did not say whose usage this is")
	}
	account, email := accountIn(record)
	if account == "" {
		return nil, errors.New("the Claude website did not say whose usage this is")
	}
	site := &claudeSite{account: account, email: email, pages: pages}
	have := map[string]bool{}
	for _, p := range pages {
		have[p.org] = true
	}
	for _, other := range orgsIn(record) {
		if have[other] || len(site.pages) >= maxClaudeOrgs {
			continue
		}
		path := "/api/organizations/" + other + "/usage"
		if query != "" {
			path += "?" + query
		}
		value, err := evaluate(fetch(path))
		if err != nil {
			break
		}
		if _, ok := ClaudeWebResets([]byte(value), time.Now()); ok {
			site.pages = append(site.pages, claudeOrgPage{org: other, body: []byte(value)})
		}
	}
	if len(site.pages) == 0 {
		return nil, errors.New("the Claude usage answer carried no reset list")
	}
	for i := range site.pages {
		q := url.Values{"organization_uuid": {site.pages[i].org}, "include_candidates": {"false"}}
		if value, err := evaluate(fetch(claudeCreditPath + "?" + q.Encode())); err == nil && value != "" {
			site.pages[i].credit = []byte(value)
		}
	}
	return site, nil
}

// whereStuck says, for the log, which page the browser showed when the usage
// did not arrive (a browser check, an error page): its path and title.
func whereStuck(conn *cdpConn) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	raw, err := conn.call(ctx, "Runtime.evaluate", map[string]any{"expression": `location.pathname + "\n" + document.title`, "returnByValue": true})
	if err != nil {
		return ""
	}
	var got struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &got) != nil || got.Result.Value == "" {
		return ""
	}
	path, title, _ := strings.Cut(got.Result.Value, "\n")
	clip := func(s string) string {
		if strings.Contains(s, "@") {
			return ""
		}
		if r := []rune(s); len(r) > 60 {
			return string(r[:60])
		}
		return s
	}
	return fmt.Sprintf(" (the page was %s, %q)", clip(path), clip(title))
}

var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// orgsIn lists the organisations in the website's account record: every
// "organization" object's uuid, in order, once each.
func orgsIn(v any) []string {
	var out []string
	seen := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			if o, ok := t["organization"].(map[string]any); ok {
				if id, _ := o["uuid"].(string); uuidRE.MatchString(id) && !seen[id] {
					seen[id] = true
					out = append(out, id)
				}
			}
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(t[k])
			}
		case []any:
			for _, x := range t {
				walk(x)
			}
		}
	}
	walk(v)
	return out
}

// firstPage returns the debugging address of the browser's first page.
func firstPage(ctx context.Context, port string) (string, error) {
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+"/json/list", nil)
		if err != nil {
			return "", errors.New("the browser gave an unusable port")
		}
		if resp, err := http.DefaultClient.Do(req); err == nil {
			var targets []struct {
				Type string `json:"type"`
				WS   string `json:"webSocketDebuggerUrl"`
			}
			err := json.NewDecoder(resp.Body).Decode(&targets)
			resp.Body.Close()
			if err == nil {
				for _, t := range targets {
					if t.Type == "page" && t.WS != "" {
						return t.WS, nil
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", errors.New("the browser opened no page in time")
		case <-time.After(150 * time.Millisecond):
		}
	}
}
