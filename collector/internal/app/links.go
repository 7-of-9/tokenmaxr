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
	"github.com/7-of-9/tokenmaxr/collector/internal/model"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
	"github.com/7-of-9/tokenmaxr/collector/internal/tray"
)

// LinkScheme is the collector's link scheme; signInLink is what a sign-in
// link asks for.
const (
	LinkScheme = buildinfo.Product
	signInLink = "claude-sign-in"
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
)

// ParseSignInLink reads a dashboard sign-in link: the account's email and
// its fleet hash, either of which may be absent (not both).
func ParseSignInLink(raw string) (email, acct string, err error) {
	raw = strings.TrimSpace(raw)
	if len(raw) > 1024 {
		return "", "", errBadLink
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, LinkScheme) || !strings.EqualFold(u.Host, signInLink) || (u.Path != "" && u.Path != "/") {
		return "", "", errBadLink
	}
	q := u.Query()
	email, acct = strings.TrimSpace(q.Get("email")), strings.TrimSpace(q.Get("acct"))
	if email != "" && (len(email) > 254 || !linkEmail.MatchString(email)) {
		return "", "", errBadLink
	}
	if acct != "" && !linkAcct.MatchString(acct) {
		return "", "", errBadLink
	}
	if email == "" && acct == "" {
		return "", "", errBadLink
	}
	return email, acct, nil
}

// OpenLink handles a link the system handed over (`open-link`): a sign-in
// link opens the sign-in window for that Claude account. The log never
// holds the email.
func (a *App) OpenLink(raw string) error {
	email, acct, err := ParseSignInLink(raw)
	if err != nil {
		return err
	}
	var hashOf func(string) string
	if sec, err := store.LoadSecrets(a.Home); err == nil {
		if k := sec.Key(); len(k) > 0 {
			hashOf = func(uuid string) string { return model.AccountHash(k, model.ProviderAnthropic, uuid) }
		}
	}
	p, err := accountusage.SignInFor(paths.Browser(a.Home), email, acct, hashOf, a.Now())
	if err != nil {
		return err
	}
	if a.Log != nil {
		a.Log.Printf("claude-web: sign-in window #%d opened from a dashboard link", p.Slot)
	}
	return nil
}
