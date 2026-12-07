package accountusage

// Reading a sign-in window while it is open (owner direction 2026-12-05: "I
// don't want it to have to close the window, I just want it to read ...
// immediately"; "When I'm signed in, I want it to bring me directly to
// usage"). The sign-in and usage windows open with a local debugging port
// (signInArgs): the browser picks a free port on 127.0.0.1 and writes it to
// the profile, and only programs on this machine can reach it. The app asks
// it every few seconds for the addresses of the window's tabs (the
// browser's /json/list, which attaches to nothing). Once a tab is on
// claude.ai past the sign-in pages, the app attaches to that tab, takes it
// to the usage page and reads it there as the hidden reading does (the
// usage request the page itself makes, then the account record), and leaves
// the window open on the usage page. Nothing is attached to a page before
// the sign-in is done, so nothing reads what is typed into the sign-in
// pages; a failed attempt is not recorded and is tried again.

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

// devToolsPortFile is where a browser started with a debugging port writes
// it, in its profile.
const devToolsPortFile = "DevToolsActivePort"

// ErrWebNotYet: the profile's open window is not signed in to claude.ai yet
// (or offers no port: a window opened by an earlier version).
var ErrWebNotYet = errors.New("the sign-in window is not signed in yet")

// signInPaths are claude.ai's pages of the sign-in itself, by the start of
// their path: a tab on one is still signing in.
var signInPaths = []string{"/login", "/logout", "/magic-link", "/oauth", "/sso", "/verify", "/auth", "/onboarding", "/invite", "/cdn-cgi"}

// signedInPage reports whether raw is a claude.ai page that only a
// signed-in account sees: on the site, past its sign-in pages, and not the
// bare home address (it sends a visitor who is signed out to /login).
func signedInPage(raw string, base *url.URL) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != base.Scheme || u.Host != base.Host || u.Path == "" || u.Path == "/" {
		return false
	}
	for _, p := range signInPaths {
		if strings.HasPrefix(u.Path, p) {
			return false
		}
	}
	return true
}

// windowTab is a tab of an open window, as /json/list lists it.
type windowTab struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	URL   string `json:"url"`
	Title string `json:"title"`
	WS    string `json:"webSocketDebuggerUrl"`
}

// browserCheck reports whether a tab shows the website's browser check
// (Cloudflare's "Just a moment..."): the owner is answering it, and the tab
// is left alone until it is done.
func browserCheck(t windowTab) bool {
	return strings.HasPrefix(strings.TrimSpace(t.Title), "Just a moment")
}

// openWindowTabs lists the tabs of the window open on profile, through its
// debugging port; ErrWebNotYet when it offers none.
func openWindowTabs(ctx context.Context, profile string) ([]windowTab, error) {
	port, err := windowPort(profile)
	if err != nil {
		return nil, err
	}
	ask, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ask, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/json/list", nil)
	if err != nil {
		return nil, ErrWebNotYet
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, ErrWebNotYet
	}
	defer resp.Body.Close()
	var tabs []windowTab
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&tabs) != nil {
		return nil, ErrWebNotYet
	}
	return tabs, nil
}

// windowPort is the debugging port the browser open on profile wrote to it;
// ErrWebNotYet when there is none.
func windowPort(profile string) (int, error) {
	b, err := os.ReadFile(filepath.Join(profile, devToolsPortFile))
	if err != nil {
		return 0, ErrWebNotYet
	}
	line, _, _ := strings.Cut(string(b), "\n")
	port, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || port <= 0 || port > 65535 {
		return 0, ErrWebNotYet
	}
	return port, nil
}

// visitOpenWindow reads the usage in the window open on profile, in its
// first tab that is signed in to claude.ai, which it leaves on the usage
// page; ErrWebNotYet while no tab is.
func visitOpenWindow(ctx context.Context, profile string) (*claudeSite, error) {
	base, err := url.Parse(claudeWebBase)
	if err != nil {
		return nil, errors.New("Claude website address is not valid")
	}
	tabs, err := openWindowTabs(ctx, profile)
	if err != nil {
		return nil, err
	}
	prev := readReader(profile)
	if prev.ConsoleOnly {
		// A window for the Console alone: read once a tab is past its
		// sign-in pages.
		s, found := consoleInTab(ctx, tabs, time.Now())
		switch {
		case !found:
			return nil, ErrWebNotYet
		case s == nil:
			return nil, errors.New("the Console did not answer")
		}
		return &claudeSite{console: s}, nil
	}
	var target *windowTab
	for i, t := range tabs {
		if t.Type == "page" && t.WS != "" && signedInPage(t.URL, base) && !browserCheck(t) {
			target = &tabs[i]
			break
		}
	}
	if target == nil {
		return nil, ErrWebNotYet
	}
	conn, fresh, err := answeringTab(ctx, profile, *target)
	if err != nil {
		return nil, err
	}
	defer conn.ws.close()
	var site *claudeSite
	if !fresh && !prev.SignInAt.After(prev.AttemptAt) {
		// Read before, and the window left open: read again where the tab
		// is, by the page's own requests, without moving it (owner report
		// 2026-12-05: a window left open was read once and its figures went
		// stale; the hidden reading cannot run while the window holds the
		// profile).
		query := prev.UsageQuery
		if query == "" {
			query = claudeUsageQuery
		}
		site, err = readAccountPages(ctx, conn, nil, query)
		if site != nil {
			site.query = query
		}
	} else {
		site, err = readUsagePage(ctx, conn, base, false)
		if errors.Is(err, ErrWebSignedOut) {
			// Sent back to the sign-in: not done after all.
			return nil, ErrWebNotYet
		}
	}
	if err == nil && site != nil {
		now := time.Now()
		consoleWindow(ctx, profile, tabs, site, prev.Console == ConsoleOK && now.Sub(prev.ConsoleReadAt) >= consoleTabEvery, now)
	}
	return site, err
}

// tabAnswerWithin is how long a tab of an open window has to answer before
// it is taken to have stopped answering.
const tabAnswerWithin = 8 * time.Second

// answeringTab attaches to tab t of the window open on profile. A tab that
// does not answer is replaced: a blank tab opens behind the others (so the
// window never closes with its last tab), the stuck one is closed, and the
// new one is read as just after a sign-in (fresh: the reading takes it to
// the usage page). Owner report 2026-12-07: a window left open for a day had
// its claude.ai tab stop answering, idle, with no dialog up; nothing was read
// for 20 hours, and the Console's figure, read after it, never could be.
func answeringTab(ctx context.Context, profile string, t windowTab) (*cdpConn, bool, error) {
	ws, err := wsDial(ctx, t.WS)
	if err != nil {
		return nil, false, err
	}
	conn := &cdpConn{ws: ws}
	probe, cancel := context.WithTimeout(ctx, tabAnswerWithin)
	_, err = conn.call(probe, "Runtime.evaluate", map[string]any{"expression": "1", "returnByValue": true})
	cancel()
	if err == nil {
		return conn, false, nil
	}
	ws.close()
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	_, pageWS, err := openTab(ctx, profile, "about:blank")
	if err != nil {
		return nil, false, errors.New("its claude.ai tab stopped answering and no new one opened: " + err.Error())
	}
	closeTab(profile, t.ID)
	if ws, err = wsDial(ctx, pageWS); err != nil {
		return nil, false, err
	}
	return &cdpConn{ws: ws}, true, nil
}

// openTab opens address in a new tab behind the others in the window open on
// profile, and gives the tab's id and its own debugging address, as the
// browser lists it.
func openTab(ctx context.Context, profile, address string) (string, string, error) {
	browser, err := browserTarget(ctx, profile)
	if err != nil {
		return "", "", err
	}
	ws, err := wsDial(ctx, browser)
	if err != nil {
		return "", "", err
	}
	raw, err := (&cdpConn{ws: ws}).call(ctx, "Target.createTarget", map[string]any{"url": address, "background": true})
	ws.close()
	if err != nil {
		return "", "", err
	}
	var made struct {
		TargetID string `json:"targetId"`
	}
	if json.Unmarshal(raw, &made) != nil || made.TargetID == "" {
		return "", "", errors.New("the window opened no tab")
	}
	wait, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for {
		if tabs, err := openWindowTabs(wait, profile); err == nil {
			for _, t := range tabs {
				if t.ID == made.TargetID && t.WS != "" {
					return made.TargetID, t.WS, nil
				}
			}
		}
		select {
		case <-wait.Done():
			closeTab(profile, made.TargetID)
			return "", "", errors.New("the window's new tab gave no address")
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// closeTab closes tab id of the window open on profile, if it can.
func closeTab(profile, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	browser, err := browserTarget(ctx, profile)
	if err != nil {
		return
	}
	ws, err := wsDial(ctx, browser)
	if err != nil {
		return
	}
	defer ws.close()
	(&cdpConn{ws: ws}).call(ctx, "Target.closeTarget", map[string]string{"targetId": id})
}

// windowCheckEvery is how often a profile open in a window is read there
// (owner direction 2026-12-07: "It needs to be probing that profile to
// actually determine, am I signed in or not ... regularly, repeatedly ...
// every fucking minute"): by the page's own requests, in the tab where it is,
// so a sign-in or a sign-out there shows on the account's line within a
// minute. A profile with no window open cannot be signed in or out but by
// its session lapsing; it is read hourly, out of sight (claude.ai answers
// frequent out-of-sight readings with its "Just a moment" check).
const windowCheckEvery = time.Minute

// WindowDue reports whether profile p, open in a window, should be read in
// that window at now: as soon as it is signed in after the window was
// opened (SignInAt after AttemptAt), then every minute (ten minutes after a
// failure), since no hidden reading can run while the window holds the
// profile.
func (p ClaudeProfile) WindowDue(now time.Time) bool {
	if !p.InUse {
		return false
	}
	if p.AttemptAt.IsZero() || p.SignInAt.After(p.AttemptAt) {
		return true
	}
	// Not signed in to the Console at the last reading, and a tab is on the
	// Console past its sign-in pages: the owner may just have signed in there
	// (claude_console.go), so it is read again soon, not in an hour.
	if p.Console == ConsoleSignedOut && now.Sub(p.AttemptAt) >= consoleRecheckAfter(now.Sub(p.SignInAt)) && consoleSignedInNow(p.Dir) {
		return true
	}
	wait := windowCheckEvery
	if p.State == "error" {
		wait = claudeWebRetry
	}
	return now.Sub(p.AttemptAt) >= wait
}

// windowHasPort reports whether the window open on profile answers on its
// debugging port: one opened before collector 0.4.44 has none.
func windowHasPort(profile string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := openWindowTabs(ctx, profile)
	return err == nil
}

// ReadClaudeWebWindow reads profile's usage in its open window once it is
// signed in (visitOpenWindow), as RefreshClaudeWeb records a reading;
// ErrWebNotYet while it is not, or when no window is open. A failure is
// not recorded on the profile: the app tries again.
func ReadClaudeWebWindow(ctx context.Context, profile, outDir string, now time.Time) ([]ClaudeWebReading, error) {
	if !profileInUse(profile) {
		return nil, ErrWebNotYet
	}
	if r, ok := readReaderPid(profile); ok && ourBrowser(profile, r) {
		// The hidden reading's own browser: it reads the profile itself.
		return nil, ErrWebNotYet
	}
	return refreshClaudeWeb(ctx, profile, outDir, now, visitOpenWindow, false)
}
