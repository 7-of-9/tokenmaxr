package accountusage

// What is left of a plan's API credit (owner direction 2026-12-06: "I want
// to see how much API is ... remaining ... It gives me $200 per month but I'm
// spending it. I want to know how much is left"). claude.ai's billing page
// says only the month's amount (ClaudeWebCredit) and which Console
// organisation receives it. What is left is the Console's (platform.claude.com,
// Billing > Promotional credits), and the Console answers only a session
// signed in to the Console itself: claude.ai's session gets "Permission
// denied" for the same request. So each collector profile is signed in to
// the Console once, by the owner, in its own window (the account's window
// opens a Console sign-in tab beside the usage page while it is not), and
// every reading then asks the Console for the organisation's credits, the
// request its billing page makes, from a plain page of the Console's own
// address (robots.txt), so the request carries the Console's session and no
// Console app loads. Nothing is read from a page before the sign-in is done.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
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

// consoleFetch is the page script that asks the Console for organisation
// org's credits: the answer's status, a newline, then its body; "" when the
// request failed.
func consoleFetch(org string) string {
	b, _ := json.Marshal("/api/organizations/" + org + "/prepaid/credits")
	return `fetch(` + string(b) + `, {credentials: 'include', headers: {accept: 'application/json'}}).then(async r => r.status + '\n' + await r.text()).catch(() => '')`
}

// consoleAnswer reads consoleFetch's value.
func consoleAnswer(value string, now time.Time) *ClaudeConsoleCredit {
	head, body, ok := strings.Cut(value, "\n")
	if !ok {
		return nil
	}
	status, err := strconv.Atoi(head)
	if err != nil {
		return nil
	}
	return ClaudeConsoleCreditOf(status, []byte(body), now)
}

// consoleOrgs are the Console organisations site's organisations are linked
// to, each once, in order.
func consoleOrgs(site *claudeSite) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range site.pages {
		if c := consoleOrgOf(p.credit); c != "" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// readConsole asks, in the page evaluate runs in (one on the Console's
// address), for the credits of each Console organisation site's
// organisations are linked to, and puts each answer on those organisations.
// A request that fails leaves the organisation without one (the last
// reading's stands).
func readConsole(evaluate func(string) (string, error), site *claudeSite, now time.Time) {
	for _, org := range consoleOrgs(site) {
		value, err := evaluate(consoleFetch(org))
		if err != nil {
			return
		}
		c := consoleAnswer(value, now)
		if c == nil {
			continue
		}
		for i := range site.pages {
			if consoleOrgOf(site.pages[i].credit) == org {
				site.pages[i].console = c
			}
		}
	}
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
// the usage page: it takes the page to the Console's address and asks there.
func consoleHidden(ctx context.Context, conn *cdpConn, site *claudeSite, now time.Time) {
	if len(consoleOrgs(site)) == 0 {
		return
	}
	if _, err := conn.call(ctx, "Page.navigate", map[string]string{"url": claudeConsolePage()}); err != nil {
		return
	}
	wait, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if onConsolePage(wait, conn) {
		readConsole(evaluator(ctx, conn), site, now)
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

// consoleWindow reads the Console for the reading of a window that is open:
// in a tab of it on the Console's address, past the sign-in pages (the owner
// has just signed in there), else, when the profile was signed in to the
// Console at its last reading (wasIn), in a tab opened behind the others
// and closed again at once. A profile that is not signed in to the Console
// is not asked (nothing would come of it), and its Console tab, while the
// owner signs in, is left alone.
func consoleWindow(ctx context.Context, profile string, tabs []windowTab, site *claudeSite, wasIn bool, now time.Time) {
	if len(consoleOrgs(site)) == 0 {
		return
	}
	for _, t := range tabs {
		if !consoleTab(t) {
			continue
		}
		ws, err := wsDial(ctx, t.WS)
		if err != nil {
			return
		}
		defer ws.close()
		readConsole(evaluator(ctx, &cdpConn{ws: ws}), site, now)
		return
	}
	if !wasIn {
		return
	}
	browser, err := browserTarget(ctx, profile)
	if err != nil {
		return
	}
	ws, err := wsDial(ctx, browser)
	if err != nil {
		return
	}
	defer ws.close()
	root := &cdpConn{ws: ws}
	raw, err := root.call(ctx, "Target.createTarget", map[string]any{"url": claudeConsolePage(), "background": true})
	if err != nil {
		return
	}
	var made struct {
		TargetID string `json:"targetId"`
	}
	if json.Unmarshal(raw, &made) != nil || made.TargetID == "" {
		return
	}
	defer func() {
		closing, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		root.call(closing, "Target.closeTarget", map[string]string{"targetId": made.TargetID})
		cancel()
	}()
	wait, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	// The new tab's own debugging address, as the browser lists it.
	pageWS := ""
	for pageWS == "" {
		if tabs, err := openWindowTabs(wait, profile); err == nil {
			for _, t := range tabs {
				if t.ID == made.TargetID && t.WS != "" {
					pageWS = t.WS
				}
			}
		}
		if pageWS != "" {
			break
		}
		select {
		case <-wait.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
	pws, err := wsDial(wait, pageWS)
	if err != nil {
		return
	}
	defer pws.close()
	page := &cdpConn{ws: pws}
	if onConsolePage(wait, page) {
		readConsole(evaluator(ctx, page), site, now)
	}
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
// for how long after the window was opened: a tab left there that stays
// signed out is not read every half minute for ever.
const (
	consoleRecheck = 30 * time.Second
	consoleWatch   = 30 * time.Minute
)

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
