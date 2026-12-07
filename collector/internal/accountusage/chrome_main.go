package accountusage

// Reading claude.ai and the Console in the owner's everyday Chrome, through
// the Chrome link (chrome_link.go; owner direction 2026-12-07: "main profile
// only"). Each reading opens two invisible tabs in Chrome's default profile
// (Target.createTarget hidden: they are on no tab strip and in no window),
// one on claude.ai and one on the Console, and asks each, with the page's
// own requests, whose session it is and what it holds (accountPages,
// consoleSessionScript), then closes them. So one machine reads the one
// claude.ai account and the one Console account its Chrome is signed in
// to; a sign-in, a sign-out or a change of account there shows at the next
// reading. Nothing is typed into or read from the owner's own tabs.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// MainChrome is what the last reading of the owner's Chrome found, kept in
// a file of the app's own.
type MainChrome struct {
	// Web is how claude.ai stood: ReaderOK, ReaderSignedOut, "error", or ""
	// before the first reading; Account, Email and Orgs whose it was.
	Web        string   `json:"web,omitempty"`
	Account    string   `json:"account,omitempty"`
	Email      string   `json:"email,omitempty"`
	Orgs       []string `json:"orgs,omitempty"`
	UsageQuery string   `json:"usageQuery,omitempty"`
	// Console is how the Console stood: ConsoleOK or ConsoleSignedOut ("" not
	// known), ConsoleAccount and ConsoleEmail whose session it is.
	Console        string `json:"console,omitempty"`
	ConsoleAccount string `json:"consoleAccount,omitempty"`
	ConsoleEmail   string `json:"consoleEmail,omitempty"`
	// AttemptAt is the last reading, ReadAt the last that read claude.ai;
	// Error what went wrong at the last, if anything.
	AttemptAt time.Time `json:"attemptAt,omitzero"`
	ReadAt    time.Time `json:"readAt,omitzero"`
	Error     string    `json:"error,omitempty"`
	// Retired is when the readings of the collector's own per-account
	// profiles (before 0.4.59) were marked as no longer read here.
	Retired time.Time `json:"retired,omitzero"`
}

// ReadMainChrome reads file; a zero MainChrome when there is none.
func ReadMainChrome(file string) MainChrome {
	var m MainChrome
	if b, err := os.ReadFile(file); err == nil && len(b) < 64<<10 {
		json.Unmarshal(b, &m)
	}
	return m
}

func writeMainChrome(file string, m MainChrome) {
	if b, err := json.Marshal(m); err == nil {
		os.MkdirAll(filepath.Dir(file), 0o700)
		writeAtomic(file, append(b, '\n'))
	}
}

// retireProfileReadings marks every reading kept in outDir as no longer read
// here and marks the Console's signed out: they came from the per-account
// profiles, which are no longer read (owner direction 2026-12-07). The main
// Chrome's own readings write them again.
func retireProfileReadings(outDir string, at time.Time) {
	files, _ := filepath.Glob(filepath.Join(outDir, "*.json"))
	for _, f := range files {
		r := readClaudeWebFile(f)
		if r == nil || r.Reader == ReaderRemoved {
			continue
		}
		r.Reader, r.AttemptAt = ReaderRemoved, at.UTC().Truncate(time.Second)
		if b, err := json.Marshal(r); err == nil {
			writeAtomic(f, append(b, '\n'))
		}
	}
	signOutConsoleReadings(outDir, "", at)
}

// signOutConsoleReadings marks the Console readings kept in outDir, but for
// account keep's, signed out at at: the Console here is no longer theirs. A
// reading keeps the time it was first seen gone, so it is sent as that
// account's newest word on its credit only until any machine's Console reads
// the account again (the server keeps the newest row of each id); its
// figures stay, since the server takes no credit row without one.
func signOutConsoleReadings(outDir, keep string, at time.Time) {
	files, _ := filepath.Glob(filepath.Join(outDir, consoleDir, "*.json"))
	for _, f := range files {
		var r ClaudeConsoleReading
		b, err := os.ReadFile(f)
		if err != nil || json.Unmarshal(b, &r) != nil {
			os.Remove(f)
			continue
		}
		if (keep != "" && r.AccountUUID == keep) || r.Credit.State != ConsoleOK {
			continue
		}
		r.Credit.State, r.Credit.ObservedAt = ConsoleSignedOut, at.UTC().Truncate(time.Second)
		if b, err := json.Marshal(r); err == nil {
			writeAtomic(f, append(b, '\n'))
		}
	}
}

// hiddenTab opens address in an invisible tab of the browser on conn,
// attaches to it as session number n (its own range of call ids) and waits
// until it has loaded on address's site. close closes the tab.
func hiddenTab(ctx context.Context, conn *cdpConn, address string, n int) (page *cdpConn, closeTab func(), err error) {
	want, err := url.Parse(address)
	if err != nil {
		return nil, nil, err
	}
	raw, err := conn.call(ctx, "Target.createTarget", map[string]any{"url": address, "hidden": true, "background": true})
	if err != nil {
		return nil, nil, errors.New("Chrome opened no tab: " + err.Error())
	}
	var made struct {
		TargetID string `json:"targetId"`
	}
	if json.Unmarshal(raw, &made) != nil || made.TargetID == "" {
		return nil, nil, errors.New("Chrome opened no tab")
	}
	closeTab = func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		conn.call(c, "Target.closeTarget", map[string]string{"targetId": made.TargetID})
	}
	raw, err = conn.call(ctx, "Target.attachToTarget", map[string]any{"targetId": made.TargetID, "flatten": true})
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err != nil || json.Unmarshal(raw, &attached) != nil || attached.SessionID == "" {
		closeTab()
		return nil, nil, errors.New("Chrome's new tab did not answer")
	}
	page = &cdpConn{ws: conn.ws, session: attached.SessionID, next: n * 1_000_000}
	origin := want.Scheme + "://" + want.Host
	last := ""
	for {
		raw, err := page.call(ctx, "Runtime.evaluate", map[string]any{"expression": `location.origin + "\n" + document.readyState + "\n" + document.title`, "returnByValue": true})
		if err == nil {
			var got struct {
				Result struct {
					Value string `json:"value"`
				} `json:"result"`
			}
			if json.Unmarshal(raw, &got) == nil {
				parts := strings.SplitN(got.Result.Value, "\n", 3)
				if len(parts) == 3 {
					last = parts[2]
					if parts[0] == origin && parts[1] == "complete" && !strings.HasPrefix(strings.TrimSpace(parts[2]), "Just a moment") {
						return page, closeTab, nil
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			closeTab()
			if strings.HasPrefix(strings.TrimSpace(last), "Just a moment") {
				return nil, nil, errors.New(want.Host + " showed its browser check")
			}
			return nil, nil, errors.New(want.Host + " did not load in time")
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// accountStatus is the status claude.ai's account request answers in the
// page evaluate runs in: 200 signed in, 401 or 403 signed out.
func accountStatus(evaluate func(string) (string, error)) (int, error) {
	v, err := evaluate(`fetch('/api/account', {credentials: 'include', headers: {accept: 'application/json'}}).then(r => String(r.status)).catch(() => '0')`)
	if err != nil {
		return 0, err
	}
	var n int
	fmt.Sscan(v, &n)
	return n, nil
}

// mainReadFor bounds each of the two tabs of a reading.
const mainReadFor = 40 * time.Second

// RefreshMainChrome reads the owner's Chrome through the link of linkFile:
// claude.ai's account to readings in outDir as a profile's reading would
// be kept, and the Console's session to its own; the outcome to stateFile.
// The first call retires the per-account profiles' readings. ErrNoChromeLink
// when no link is open.
func RefreshMainChrome(ctx context.Context, linkFile, stateFile, outDir string, now time.Time) (MainChrome, error) {
	prev := ReadMainChrome(stateFile)
	st := prev
	at := now.UTC().Truncate(time.Second)
	if st.Retired.IsZero() {
		retireProfileReadings(outDir, at)
		st.Retired = at
		writeMainChrome(stateFile, st)
	}
	conn, err := dialChromeLink(ctx, linkFile)
	if err != nil {
		return st, err
	}
	defer conn.ws.close()
	st.AttemptAt, st.Error = at, ""

	// claude.ai.
	var site *claudeSite
	signedOut := false
	webCtx, cancel := context.WithTimeout(ctx, mainReadFor)
	page, closeWeb, werr := hiddenTab(webCtx, conn, claudeWebBase+"/robots.txt", 1)
	if werr == nil {
		evaluate := evaluator(webCtx, page)
		var status int
		if status, werr = accountStatus(evaluate); werr == nil {
			switch status {
			case 200:
				query := prev.UsageQuery
				if query == "" {
					query = claudeUsageQuery
				}
				site, werr = accountPages(evaluate, nil, query)
			case 401, 403:
				signedOut = true
			default:
				werr = fmt.Errorf("claude.ai answered %d", status)
			}
		}
		closeWeb()
	}
	cancel()

	// The Console.
	var sess *consoleSession
	conCtx, cancel := context.WithTimeout(ctx, mainReadFor)
	page, closeConsole, cerr := hiddenTab(conCtx, conn, claudeConsolePage(), 2)
	if cerr == nil {
		if sess = readConsoleSession(evaluator(conCtx, page), now); sess == nil {
			cerr = errors.New("the Console did not answer")
		}
		closeConsole()
	}
	cancel()

	switch {
	case signedOut:
		st.Web = ReaderSignedOut
		if prev.Account != "" && prev.Web == ReaderOK {
			markReadings(outDir, prev.Account, prev.Orgs, ReaderSignedOut, at)
		}
	case werr != nil:
		st.Web, st.Error = "error", "claude.ai: "+werr.Error()
	default:
		applySession(site, sess)
		if sess != nil {
			// The Console here is another account's: what is left of this
			// one's credit is not known here.
			for i := range site.pages {
				if site.pages[i].console == nil && consoleOrgOf(site.pages[i].credit) != "" {
					site.pages[i].console = &ClaudeConsoleCredit{State: ConsoleSignedOut, ObservedAt: sess.At}
				}
			}
		}
		_, orgs, err := writeSiteReadings(outDir, site, at)
		if err != nil {
			st.Web, st.Error = "error", err.Error()
			break
		}
		if prev.Account != "" && prev.Account != site.account {
			markReadings(outDir, prev.Account, prev.Orgs, ReaderRemoved, at)
		} else if gone := missing(prev.Orgs, orgs); len(gone) > 0 {
			markReadings(outDir, site.account, gone, ReaderRemoved, at)
		}
		st.Web, st.Account, st.Email, st.Orgs, st.ReadAt = ReaderOK, site.account, site.email, orgs, at
		if site.query != "" {
			st.UsageQuery = site.query
		}
	}
	switch {
	case sess == nil:
		if st.Error == "" && cerr != nil {
			st.Error = "the Console: " + cerr.Error()
		}
	case sess.SignedOut:
		st.Console, st.ConsoleAccount, st.ConsoleEmail = ConsoleSignedOut, "", ""
		signOutConsoleReadings(outDir, "", at)
	default:
		st.Console, st.ConsoleAccount, st.ConsoleEmail = ConsoleOK, sess.Account, sess.Email
		signOutConsoleReadings(outDir, sess.Account, at)
		writeConsoleReadings(outDir, sess)
	}
	writeMainChrome(stateFile, st)
	if werr != nil && cerr != nil {
		return st, werr
	}
	return st, nil
}

// lastChromeProfile is the profile Chrome used last (its Local State), the
// owner's everyday one: "" when it does not say.
func lastChromeProfile() string {
	b, err := os.ReadFile(filepath.Join(ChromeUserData(), "Local State"))
	if err != nil || len(b) > 32<<20 {
		return ""
	}
	var st struct {
		Profile struct {
			LastUsed string `json:"last_used"`
		} `json:"profile"`
	}
	if json.Unmarshal(b, &st) != nil || strings.ContainsAny(st.Profile.LastUsed, `/\`) {
		return ""
	}
	return st.Profile.LastUsed
}

// OpenInChrome opens address in a tab of the owner's everyday Chrome, in
// front (its last used profile), as a click on a link would.
func OpenInChrome(address string) error {
	if u, err := url.Parse(address); err != nil || (u.Scheme != "https" && u.Scheme != "chrome") {
		return errors.New("not an address to open")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", "-a", "Google Chrome", address)
	default:
		exe := ""
		for _, c := range browserCandidates() {
			if strings.Contains(strings.ToLower(c), "chrome") {
				if _, err := os.Stat(c); err == nil {
					exe = c
					break
				}
			}
		}
		if exe == "" {
			return ErrNoBrowser
		}
		args := []string{address}
		if p := lastChromeProfile(); p != "" {
			args = []string{"--profile-directory=" + p, address}
		}
		cmd = exec.Command(exe, args...)
	}
	if err := cmd.Start(); err != nil {
		return errors.New("Chrome did not open")
	}
	go cmd.Wait()
	return nil
}

// Addresses the app opens in Chrome.
func ClaudeWebLoginPage() string     { return claudeWebBase + "/login" }
func ClaudeWebUsagePage() string     { return claudeWebBase + "/settings/usage" }
func ClaudeConsoleLoginPage() string { return claudeConsoleLogin() }
func ClaudeConsoleBillingPage() string {
	return claudeConsoleBilling()
}

// ChromeDebugSwitch is the page of Chrome's remote-debugging switch.
const ChromeDebugSwitch = "chrome://inspect/#remote-debugging"
