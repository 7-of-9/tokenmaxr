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
	b, err := os.ReadFile(filepath.Join(profile, devToolsPortFile))
	if err != nil {
		return nil, ErrWebNotYet
	}
	line, _, _ := strings.Cut(string(b), "\n")
	port, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || port <= 0 || port > 65535 {
		return nil, ErrWebNotYet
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
	target := ""
	for _, t := range tabs {
		if t.Type == "page" && t.WS != "" && signedInPage(t.URL, base) && !browserCheck(t) {
			target = t.WS
			break
		}
	}
	if target == "" {
		return nil, ErrWebNotYet
	}
	ws, err := wsDial(ctx, target)
	if err != nil {
		return nil, err
	}
	defer ws.close()
	if !readReader(profile).SignInAt.After(readReader(profile).AttemptAt) {
		// Read before, and the window left open: read again where the tab
		// is, by the page's own requests, without moving it (owner report
		// 2026-12-05: a window left open was read once and its figures went
		// stale; the hidden reading cannot run while the window holds the
		// profile).
		query := readReader(profile).UsageQuery
		if query == "" {
			query = claudeUsageQuery
		}
		site, err := readAccountPages(ctx, &cdpConn{ws: ws}, nil, query)
		if site != nil {
			site.query = query
		}
		return site, err
	}
	site, err := readUsagePage(ctx, &cdpConn{ws: ws}, base, false)
	if errors.Is(err, ErrWebSignedOut) {
		// Sent back to the sign-in: not done after all.
		return nil, ErrWebNotYet
	}
	return site, err
}

// WindowDue reports whether profile p, open in a window, should be read in
// that window at now: as soon as it is signed in after the window was
// opened (SignInAt after AttemptAt), then on the turn a hidden reading would
// have (hourly; ten minutes after a failure), since none can run while the
// window holds the profile.
func (p ClaudeProfile) WindowDue(now time.Time) bool {
	if !p.InUse {
		return false
	}
	if p.AttemptAt.IsZero() || p.SignInAt.After(p.AttemptAt) {
		return true
	}
	wait := ClaudeWebEvery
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
