package app

// The dashboard's sign-in button (owner direction 2026-12-03): a link
// tokenmaxr://claude-sign-in?email=<email>&acct=<account hash> that the
// system hands to this collector, which opens the Chrome window for that
// Claude account (accountusage.SignInFor) with a page naming the account.
// On Windows the app registers the tokenmaxr: link for the user
// (HKCU\Software\Classes\tokenmaxr) when it is installed and each time it
// starts, running <home>\bin\tokenmaxrw.exe open-link "<link>"; uninstall
// removes it. Chrome asks before it hands a link over.
//
// A link may come from any page, so it can do nothing but open that window:
// the address it opens is fixed, the email is checked and shown as text,
// and a profile never signed in is reused rather than a new one made.

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/7-of-9/tokenmaxr/collector/internal/accountusage"
	"github.com/7-of-9/tokenmaxr/collector/internal/buildinfo"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/tray"
)

// LinkScheme is the collector's link scheme; signInLink is what a sign-in
// link asks for, consoleLink a Console sign-in link: the account's window
// with a tab on the Console's sign-in page, so that what is left of the
// plan's API credit can be read (owner direction 2026-12-06; the dashboard
// shows it on the credit of an account whose profile is not signed in to the
// Console). Both take the same query.
const (
	LinkScheme  = buildinfo.Product
	signInLink  = "claude-sign-in"
	consoleLink = "claude-console"
)

// URLScheme registers the link scheme with the system (tests pass fakes).
type URLScheme interface {
	// Command is what the scheme runs now, "" when it is not registered.
	Command() (string, error)
	Register(command, icon string) error
	Unregister() error
}

// defaultURLScheme is the system's (links_windows.go); the package's
// TestMain replaces it, so tests never touch the real registry.
var defaultURLScheme URLScheme = noURLScheme{}

type noURLScheme struct{}

func (noURLScheme) Command() (string, error)      { return "", nil }
func (noURLScheme) Register(string, string) error { return errors.ErrUnsupported }
func (noURLScheme) Unregister() error             { return nil }

// urlScheme is the scheme this install manages, or nil: a fake when a test
// set one, else the system's, on Windows and for the default home only.
func (a *App) urlScheme() URLScheme {
	if a.URLScheme != nil {
		return a.URLScheme
	}
	if runtime.GOOS != "windows" || !paths.IsDefaultHome(a.Home) {
		return nil
	}
	return defaultURLScheme
}

// linkCommand runs the windowsgui binary, so no console window opens.
func (a *App) linkCommand() string {
	return `"` + a.binPath(true) + `" open-link "%1"`
}

// registerLinks registers the scheme, or brings it up to date. It reports
// whether it changed anything.
func (a *App) registerLinks() (bool, error) {
	us := a.urlScheme()
	if us == nil {
		return false, nil
	}
	want := a.linkCommand()
	if got, err := us.Command(); err == nil && got == want {
		return false, nil
	}
	icon := filepath.Join(paths.Bin(a.Home), startMenuIconName())
	if !fileExists(icon) {
		if err := os.MkdirAll(filepath.Dir(icon), 0o755); err == nil {
			os.WriteFile(icon, tray.IconICO(tray.Green), 0o644)
		}
	}
	return true, us.Register(want, icon)
}

// removeLinks removes the scheme; it reports whether there was one.
func (a *App) removeLinks() (bool, error) {
	us := a.urlScheme()
	if us == nil {
		return false, nil
	}
	if got, _ := us.Command(); got == "" {
		return false, nil
	}
	return true, us.Unregister()
}

var (
	errBadLink = errors.New("this is not a " + buildinfo.Product + " sign-in link")
	linkEmail  = regexp.MustCompile(`^[A-Za-z0-9._%+'-]{1,64}@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,24}$`)
	linkAcct   = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
	linkKinds  = map[string]bool{"personal": true, "team": true, "enterprise": true}
)

// ParseSignInLink reads a dashboard sign-in link: the account's email and
// the line it is on (its account's fleet hash, and since collector 0.4.38
// its organisation's hash and kind, org and kind, both or neither). The
// email or the account may be absent (not both).
func ParseSignInLink(raw string) (email string, line accountusage.SignInLine, err error) {
	kind, email, line, err := parseLink(raw)
	if err == nil && kind != signInLink {
		return "", accountusage.SignInLine{}, errBadLink
	}
	return email, line, err
}

// parseLink reads a sign-in or Console link: what it asks for (signInLink,
// consoleLink), then as ParseSignInLink.
func parseLink(raw string) (kind, email string, line accountusage.SignInLine, err error) {
	raw = strings.TrimSpace(raw)
	if len(raw) > 1024 {
		return "", "", line, errBadLink
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, LinkScheme) || (u.Path != "" && u.Path != "/") {
		return "", "", line, errBadLink
	}
	switch kind = strings.ToLower(u.Host); kind {
	case signInLink, consoleLink:
	default:
		return "", "", line, errBadLink
	}
	q := u.Query()
	email = strings.TrimSpace(q.Get("email"))
	line = accountusage.SignInLine{Acct: strings.TrimSpace(q.Get("acct")), Org: strings.TrimSpace(q.Get("org")), Kind: strings.TrimSpace(q.Get("kind"))}
	switch {
	case email != "" && (len(email) > 254 || !linkEmail.MatchString(email)),
		line.Acct != "" && !linkAcct.MatchString(line.Acct),
		line.Org != "" && (line.Acct == "" || !linkAcct.MatchString(line.Org)),
		(line.Org == "") != (line.Kind == ""),
		line.Kind != "" && !linkKinds[line.Kind],
		email == "" && line.Acct == "":
		return "", "", accountusage.SignInLine{}, errBadLink
	}
	return kind, email, line, nil
}

// OpenLink handles a link the system handed over (`open-link`): a sign-in
// link opens the sign-in window for that Claude account; a Console link a
// window to sign in to the Console for it (consoleSignIn): the account's own
// where a profile here reads it, else one for the Console alone. The log
// never holds the email.
func (a *App) OpenLink(raw string) error {
	kind, email, line, err := parseLink(raw)
	if err != nil {
		return err
	}
	// Since 0.4.59 every sign-in is made in the owner's own Chrome here
	// (owner direction 2026-12-07: "main profile only"), whichever account
	// the link names: Chrome holds one account per site.
	_, _ = email, line
	address, what := accountusage.ClaudeWebLoginPage(), "claude.ai's sign-in"
	if kind == consoleLink {
		address, what = accountusage.ClaudeConsoleLoginPage(), "the Console's sign-in"
	}
	if err := accountusage.OpenInChrome(address); err != nil {
		return err
	}
	a.markChromeFast()
	if a.Log != nil {
		a.Log.Printf("claude-web: %s opened in Chrome from a dashboard link", what)
	}
	return nil
}
