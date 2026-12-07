package accountusage

// What is left of a plan's API credit (owner direction 2026-12-06: "I want
// to see how much API is ... remaining ... It gives me $200 per month but I'm
// spending it. I want to know how much is left"). claude.ai's billing page
// says only the month's amount (ClaudeWebCredit) and which Console
// organisation receives it. What is left is the Console's (platform.claude.com,
// Billing > Promotional credits), and the Console answers only a session
// signed in to the Console itself: claude.ai's session gets "Permission
// denied" for the same request. So the owner signs in to the Console once
// for each account, in a collector window on any machine (owner direction
// 2026-12-07: "It just needs to be signed in somewhere"): the account's own
// window where this machine reads it, else a window opened for the Console
// alone (ClaudeReader.ConsoleOnly). Every reading of a profile signed in to
// the Console then asks it, from a plain page of the Console's own address
// (robots.txt, so the requests carry the Console's session and no Console
// app loads), whose session it is and, for each of its organisations, the
// claude.ai organisation whose plan grants it credit and what is left: the
// requests its billing page makes. The Console's account is the claude.ai
// account, so what is left goes on that account's line whichever machine
// read it. Nothing is read from a page before the sign-in is done.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// claudeConsoleBase is the Console; tests point it at a local server.
var claudeConsoleBase = "https://platform.claude.com"

// claudeConsolePage is the Console address a reading asks from, and
// claudeConsoleLogin where the owner signs in.
func claudeConsolePage() string  { return claudeConsoleBase + "/robots.txt" }
func claudeConsoleLogin() string { return claudeConsoleBase + "/login" }

// claudeConsoleBilling is the Console's billing page (its own menu's link,
// seen 2026-12-07), which lists the promotional credits.
func claudeConsoleBilling() string { return claudeConsoleBase + "/spending/billing" }

// How a profile's Console reading went: ConsoleOK, or ConsoleSignedOut (the
// profile is not signed in to the Console, so what is left is not known).
const (
	ConsoleOK        = "ok"
	ConsoleSignedOut = "signed-out"
)

// ClaudeConsoleCredit is what the Console says is left of the plan's API
// credit on the organisation linked to a claude.ai organisation.
type ClaudeConsoleCredit struct {
	State string `json:"state"`
	// Remaining and Granted are in the currency's minor units (cents), over
	// the plan's credit grants that have not expired; ExpiresAt is when the
	// first of those with something left expires.
	Remaining  int64      `json:"remaining"`
	Granted    int64      `json:"granted"`
	Currency   string     `json:"currency,omitempty"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty"`
	ObservedAt time.Time  `json:"observedAt"`
}

// consoleOrgOf is the Console organisation a claude.ai organisation's
// monthly credit goes to, from claude.ai's link answer (the body
// ClaudeWebCredit reads); "" when there is none.
func consoleOrgOf(link []byte) string {
	var v struct {
		Status string `json:"status"`
		Link   *struct {
			ConsoleOrg *struct {
				ID string `json:"id"`
			} `json:"console_org"`
		} `json:"link"`
	}
	if json.Unmarshal(link, &v) != nil || v.Status != "linked" || v.Link == nil || v.Link.ConsoleOrg == nil || !uuidRE.MatchString(v.Link.ConsoleOrg.ID) {
		return ""
	}
	return v.Link.ConsoleOrg.ID
}

// consoleCreditProgram is the program a plan's API credit is granted under
// ("subscription_api_credit", 2026-12-06): any program of that family counts.
const consoleCreditProgram = "subscription"

// ClaudeConsoleCreditOf reads the Console's answer to the credits request
// (its HTTP status and body) at now: the plan's credit grants that have not
// expired, together; signed out on the Console's "invalid session" answer
// (403, account_session_invalid; 401); nil when the answer is not understood.
func ClaudeConsoleCreditOf(status int, body []byte, now time.Time) *ClaudeConsoleCredit {
	at := now.UTC().Truncate(time.Second)
	if status == http.StatusUnauthorized || (status == http.StatusForbidden && strings.Contains(string(body), "account_session_invalid")) {
		return &ClaudeConsoleCredit{State: ConsoleSignedOut, ObservedAt: at}
	}
	if status != http.StatusOK {
		return nil
	}
	var v struct {
		Promo *[]struct {
			Remaining *int64  `json:"remaining_amount_minor_units"`
			Granted   *int64  `json:"granted_amount_minor_units"`
			Currency  string  `json:"currency"`
			Program   string  `json:"program_id"`
			Expires   *string `json:"expires_at"`
			Shown     *string `json:"shown_expires_at"`
		} `json:"promo_tranches"`
	}
	if json.Unmarshal(body, &v) != nil || v.Promo == nil {
		return nil
	}
	c := &ClaudeConsoleCredit{State: ConsoleOK, Currency: "USD", ObservedAt: at}
	for _, t := range *v.Promo {
		if !strings.HasPrefix(t.Program, consoleCreditProgram) || t.Remaining == nil || t.Granted == nil ||
			*t.Remaining < 0 || *t.Granted < *t.Remaining || *t.Granted > maxConsoleMinor {
			continue
		}
		// The expiry the Console shows (a few days before the grant's own).
		var expires *time.Time
		for _, s := range []*string{t.Shown, t.Expires} {
			if s == nil {
				continue
			}
			if e, err := time.Parse(time.RFC3339, *s); err == nil {
				e = e.UTC()
				expires = &e
				break
			}
		}
		if expires != nil && !expires.After(now) {
			continue
		}
		if currencyCode(t.Currency) {
			c.Currency = t.Currency
		}
		c.Remaining += *t.Remaining
		c.Granted += *t.Granted
		if *t.Remaining > 0 && expires != nil && (c.ExpiresAt == nil || expires.Before(*c.ExpiresAt)) {
			c.ExpiresAt = expires
		}
	}
	return c
}

// maxConsoleMinor bounds an amount the Console may report (a million dollars).
const maxConsoleMinor = 100_000_000

func currencyCode(s string) bool {
	if len(s) != 3 {
		return false
	}
	for _, r := range s {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// consoleSessionScript asks the Console, as its own pages do, whose session
// it is, its organisations, and for each the claude.ai organisation whose
// plan grants it credit (the billing page's link request) and its credits:
// each answer as [status, body]. The Console answers in the session's own
// name, and its account is the claude.ai account (the same id, checked
// 2026-12-07), so a Console sign-in made in any profile on any machine says
// whose credit it is (owner direction 2026-12-07: "It just needs to be
// signed in somewhere, right?").
const consoleSessionScript = `(async () => {
  const get = async (p) => { try { const r = await fetch(p, {credentials: 'include', headers: {accept: 'application/json'}}); return [r.status, await r.text()]; } catch (e) { return [0, '']; } };
  const out = {account: await get('/api/account'), orgs: []};
  if (out.account[0] !== 200) return JSON.stringify(out);
  let ids = [];
  try { ids = JSON.parse((await get('/api/organizations'))[1]).map((o) => o && o.uuid).filter((u) => typeof u === 'string' && /^[0-9a-f-]{36}$/.test(u)); } catch (e) {}
  for (const id of ids.slice(0, 10)) {
    const link = await get('/api/quirky-lollipop/organizations/' + id + '/link-state?include_linkable_plans=true');
    if (link[0] !== 200) continue;
    out.orgs.push({id, link: link[1], credits: await get('/api/organizations/' + id + '/prepaid/credits')});
  }
  return JSON.stringify(out);
})()`

// consoleSession is a Console session's answer: signed out, or whose
// session it is and, for each of its organisations that a Claude plan grants
// credit to, what is left.
type consoleSession struct {
	SignedOut bool
	At        time.Time
	Account   string
	Email     string
	Orgs      []consoleOrgReading
}

type consoleOrgReading struct {
	ConsoleOrg, ClaudeOrg string
	// Monthly is the plan's monthly credit in cents, as the link says.
	Monthly int64
	Credit  ClaudeConsoleCredit
}

// consoleAnswerOf reads one [status, body] answer of consoleSessionScript.
func consoleAnswerOf(raw []json.RawMessage) (int, string, bool) {
	if len(raw) != 2 {
		return 0, "", false
	}
	var status int
	var body string
	if json.Unmarshal(raw[0], &status) != nil || json.Unmarshal(raw[1], &body) != nil {
		return 0, "", false
	}
	return status, body, true
}

// consoleSessionOf reads consoleSessionScript's value at now; nil when it is
// not understood.
func consoleSessionOf(value string, now time.Time) *consoleSession {
	var v struct {
		Account []json.RawMessage `json:"account"`
		Orgs    []struct {
			ID      string            `json:"id"`
			Link    string            `json:"link"`
			Credits []json.RawMessage `json:"credits"`
		} `json:"orgs"`
	}
	if json.Unmarshal([]byte(value), &v) != nil {
		return nil
	}
	status, body, ok := consoleAnswerOf(v.Account)
	if !ok {
		return nil
	}
	at := now.UTC().Truncate(time.Second)
	if c := ClaudeConsoleCreditOf(status, []byte(body), now); c != nil && c.State == ConsoleSignedOut {
		return &consoleSession{SignedOut: true, At: at}
	}
	var acct struct {
		UUID  string `json:"uuid"`
		Email string `json:"email_address"`
	}
	if status != http.StatusOK || json.Unmarshal([]byte(body), &acct) != nil || !uuidRE.MatchString(acct.UUID) {
		return nil
	}
	s := &consoleSession{At: at, Account: acct.UUID, Email: acct.Email}
	for _, o := range v.Orgs {
		var link struct {
			Status string `json:"status"`
			Link   *struct {
				Organization *struct {
					ID string `json:"id"`
				} `json:"organization"`
			} `json:"link"`
			Monthly *int64 `json:"monthly_credit_usd_cents"`
		}
		if !uuidRE.MatchString(o.ID) || json.Unmarshal([]byte(o.Link), &link) != nil || link.Status != "linked" ||
			link.Link == nil || link.Link.Organization == nil || !uuidRE.MatchString(link.Link.Organization.ID) {
			continue
		}
		status, body, ok := consoleAnswerOf(o.Credits)
		if !ok {
			continue
		}
		c := ClaudeConsoleCreditOf(status, []byte(body), now)
		if c == nil || c.State != ConsoleOK {
			continue
		}
		r := consoleOrgReading{ConsoleOrg: o.ID, ClaudeOrg: link.Link.Organization.ID, Credit: *c}
		if link.Monthly != nil && *link.Monthly > 0 && *link.Monthly <= maxConsoleMinor {
			r.Monthly = *link.Monthly
		}
		s.Orgs = append(s.Orgs, r)
	}
	return s
}

// readConsoleSession asks the Console, in the page evaluate runs in (one on
// the Console's address), for its session's answer; nil when it gave none.
func readConsoleSession(evaluate func(string) (string, error), now time.Time) *consoleSession {
	value, err := evaluate(consoleSessionScript)
	if err != nil {
		return nil
	}
	return consoleSessionOf(value, now)
}

// applySession keeps s on site and puts, on each of site's organisations
// whose credit goes to a Console organisation, what s says of it: signed
// out, or what is left (a session of another account leaves it unknown).
func applySession(site *claudeSite, s *consoleSession) {
	if s == nil {
		return
	}
	site.console = s
	for i := range site.pages {
		c := consoleOrgOf(site.pages[i].credit)
		if c == "" {
			continue
		}
		if s.SignedOut {
			site.pages[i].console = &ClaudeConsoleCredit{State: ConsoleSignedOut, ObservedAt: s.At}
			continue
		}
		for _, o := range s.Orgs {
			if o.ConsoleOrg == c {
				credit := o.Credit
				site.pages[i].console = &credit
			}
		}
	}
}

// sessionState is how the Console stands for a profile by its session's
// answer s: ConsoleSignedOut, ConsoleOK, or "" when it was not asked.
func sessionState(s *consoleSession) string {
	switch {
	case s == nil:
		return ""
	case s.SignedOut:
		return ConsoleSignedOut
	}
	return ConsoleOK
}

// consoleLinked reports whether any of site's organisations has its plan's
// credit go to a Console organisation.
func consoleLinked(site *claudeSite) bool {
	for _, p := range site.pages {
		if consoleOrgOf(p.credit) != "" {
			return true
		}
	}
	return false
}

// consoleDir is the folder, in the readings' folder, of what Console
// sessions said is left of each plan's API credit: one file per claude.ai
// organisation, whichever profile's session said it.
const consoleDir = "console"

// ClaudeConsoleReading is what a Console session said is left of the API
// credit a claude.ai organisation's plan grants.
type ClaudeConsoleReading struct {
	Schema      int    `json:"schema"`
	AccountUUID string `json:"accountUuid"`
	Email       string `json:"email,omitempty"`
	// OrgUUID is the claude.ai organisation, ConsoleOrg the Console's.
	OrgUUID    string `json:"organizationUuid"`
	ConsoleOrg string `json:"consoleOrganizationUuid"`
	// Monthly is the plan's monthly credit in cents (0 when not known).
	Monthly int64               `json:"monthly,omitempty"`
	Credit  ClaudeConsoleCredit `json:"credit"`
}

// writeConsoleReadings keeps, in outDir, what session s said of each
// organisation.
func writeConsoleReadings(outDir string, s *consoleSession) {
	if s == nil || s.SignedOut || outDir == "" || len(s.Orgs) == 0 {
		return
	}
	dir := filepath.Join(outDir, consoleDir)
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	for _, o := range s.Orgs {
		r := ClaudeConsoleReading{Schema: 1, AccountUUID: s.Account, Email: s.Email, OrgUUID: o.ClaudeOrg, ConsoleOrg: o.ConsoleOrg,
			Monthly: o.Monthly, Credit: o.Credit}
		if b, err := json.Marshal(r); err == nil {
			writeAtomic(claudeWebFile(dir, "console", o.ClaudeOrg), append(b, '\n'))
		}
	}
}

// ReadClaudeConsole returns what Console sessions said, as kept in outDir:
// ConsoleOK, or ConsoleSignedOut once the Console here is no longer the
// account's (signOutConsoleReadings).
func ReadClaudeConsole(outDir string) []ClaudeConsoleReading {
	if outDir == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(outDir, consoleDir, "*.json"))
	var out []ClaudeConsoleReading
	for _, f := range files {
		info, err := os.Stat(f)
		if err != nil || info.Size() > 64<<10 {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var r ClaudeConsoleReading
		if json.Unmarshal(b, &r) != nil || r.Schema != 1 || !uuidRE.MatchString(r.AccountUUID) || !uuidRE.MatchString(r.OrgUUID) ||
			(r.Credit.State != ConsoleOK && r.Credit.State != ConsoleSignedOut) || r.Credit.ObservedAt.IsZero() {
			continue
		}
		out = append(out, r)
	}
	return out
}

// evaluator runs page scripts on conn and gives back their string value.
func evaluator(ctx context.Context, conn *cdpConn) func(string) (string, error) {
	return func(expression string) (string, error) {
		raw, err := conn.call(ctx, "Runtime.evaluate", map[string]any{"expression": expression, "awaitPromise": true, "returnByValue": true})
		if err != nil {
			return "", err
		}
		var got struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		if json.Unmarshal(raw, &got) != nil {
			return "", errors.New("the browser sent an unreadable answer")
		}
		return got.Result.Value, nil
	}
}

// onConsolePage waits until the page on conn is a loaded page of the
// Console's address that is not its browser check, or ctx ends.
func onConsolePage(ctx context.Context, conn *cdpConn) bool {
	evaluate := evaluator(ctx, conn)
	for {
		if v, err := evaluate(`location.origin + '\n' + document.readyState + '\n' + document.title`); err == nil {
			origin, rest, _ := strings.Cut(v, "\n")
			state, title, _ := strings.Cut(rest, "\n")
			if origin == claudeConsoleBase && state == "complete" && !strings.HasPrefix(strings.TrimSpace(title), "Just a moment") {
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// consoleHidden reads the Console in the hidden reading's own page, after
// the usage page: it takes the page to the Console's address and asks there,
// when one of site's organisations has its credit go to the Console or the
// profile was signed in to the Console at its last reading (wanted).
func consoleHidden(ctx context.Context, conn *cdpConn, site *claudeSite, wanted bool, now time.Time) {
	if !wanted && !consoleLinked(site) {
		return
	}
	if _, err := conn.call(ctx, "Page.navigate", map[string]string{"url": claudeConsolePage()}); err != nil {
		return
	}
	wait, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if onConsolePage(wait, conn) {
		applySession(site, readConsoleSession(evaluator(ctx, conn), now))
	}
}

// consoleTab reports whether t is a tab on the Console's address that the
// owner is not signing in on: past its sign-in pages, not its public pages
// (documentation), and not its browser check.
func consoleTab(t windowTab) bool {
	u, err := url.Parse(t.URL)
	if err != nil || t.Type != "page" || t.WS == "" || u.Scheme+"://"+u.Host != claudeConsoleBase || browserCheck(t) {
		return false
	}
	for _, p := range append(append([]string{}, signInPaths...), "/docs", "/cookbook", "/api") {
		if strings.HasPrefix(u.Path, p) {
			return false
		}
	}
	return u.Path != "" && u.Path != "/"
}

// consoleTabEvery is how often an open window signed in to the Console, with
// no tab of its own on the Console, has one opened behind the others to read
// it: the window is read every minute (windowCheckEvery), and a tab opened
// and closed every minute would flicker in the owner's tab strip.
const consoleTabEvery = 15 * time.Minute

// consoleWindow reads the Console for the reading of a window that is open:
// in a tab of it on the Console's address, past the sign-in pages (the owner
// has just signed in there), else, when the profile was signed in to the
// Console at its last reading and that is consoleTabEvery ago (wasIn), in a
// tab opened behind the others and closed again at once. A profile that is not signed in to the Console
// is not asked (nothing would come of it), and its Console tab, while the
// owner signs in, is left alone.
func consoleWindow(ctx context.Context, profile string, tabs []windowTab, site *claudeSite, wasIn bool, now time.Time) {
	if s, found := consoleInTab(ctx, tabs, now); found {
		applySession(site, s)
		return
	}
	if !wasIn {
		return
	}
	id, pageWS, err := openTab(ctx, profile, claudeConsolePage())
	if err != nil {
		return
	}
	defer closeTab(profile, id)
	wait, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	pws, err := wsDial(wait, pageWS)
	if err != nil {
		return
	}
	defer pws.close()
	page := &cdpConn{ws: pws}
	if onConsolePage(wait, page) {
		applySession(site, readConsoleSession(evaluator(ctx, page), now))
	}
}

// consoleInTab reads the Console session in the first of tabs on the
// Console's address past its sign-in pages: found when there is one, with
// its answer (nil when it gave none).
func consoleInTab(ctx context.Context, tabs []windowTab, now time.Time) (*consoleSession, bool) {
	for _, t := range tabs {
		if !consoleTab(t) {
			continue
		}
		ws, err := wsDial(ctx, t.WS)
		if err != nil {
			return nil, true
		}
		defer ws.close()
		return readConsoleSession(evaluator(ctx, &cdpConn{ws: ws}), now), true
	}
	return nil, false
}

// browserTarget is the debugging address of the browser itself (not one of
// its pages) of the window open on profile.
func browserTarget(ctx context.Context, profile string) (string, error) {
	port, err := windowPort(profile)
	if err != nil {
		return "", err
	}
	ask, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ask, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/json/version", nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var v struct {
		WS string `json:"webSocketDebuggerUrl"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&v) != nil || v.WS == "" {
		return "", errors.New("the window's browser gave no address")
	}
	return v.WS, nil
}

// consoleState is how the Console stands for a profile after a reading: the
// readings' Console answers together (signed out when any organisation's
// is; "" when none was asked).
func consoleState(readings []ClaudeWebReading) string {
	state := ""
	for _, r := range readings {
		if r.Console == nil {
			continue
		}
		if r.Console.State == ConsoleSignedOut {
			return ConsoleSignedOut
		}
		state = r.Console.State
	}
	return state
}

// consoleRecheck is how soon a window is read again while its profile is not
// signed in to the Console and a tab of it is on the Console past the
// sign-in pages: the owner may just have signed in there. consoleWatch is
// for how long after the window was opened; after it, consoleLaterRecheck,
// so a tab left there that stays signed out is not read every half minute
// for ever, and a sign-in done in a window left open for a day is still read
// within minutes, not on the hourly turn (owner report 2026-12-07).
const (
	consoleRecheck      = 30 * time.Second
	consoleWatch        = 30 * time.Minute
	consoleLaterRecheck = 5 * time.Minute
)

// consoleRecheckAfter is how soon after its last reading a window opened
// open ago is read again while a tab of it may just have been signed in to
// the Console.
func consoleRecheckAfter(open time.Duration) time.Duration {
	if open < consoleWatch {
		return consoleRecheck
	}
	return consoleLaterRecheck
}

// consoleSignedInNow reports whether the window open on profile has a tab on
// the Console past its sign-in pages (it asks the browser for its tabs'
// addresses only).
func consoleSignedInNow(profile string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tabs, err := openWindowTabs(ctx, profile)
	if err != nil {
		return false
	}
	for _, t := range tabs {
		if consoleTab(t) {
			return true
		}
	}
	return false
}
