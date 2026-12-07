package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/accountusage"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/tray"
)

// The claude-web commands: the owner's side of the Claude website reading
// (accountusage/claude_web*.go). Each Claude account has its own browser
// profile here, numbered; signing in is the owner's own act, in an ordinary
// browser window, and the collector attaches to its pages only once the
// sign-in is done (accountusage/claude_web_window.go).

// ClaudeWebCLI runs `claude-web <sub> [N]`.
func (a *App) ClaudeWebCLI(ctx context.Context, sub string, args []string, passkeys bool) error {
	slot, email := 0, ""
	if len(args) > 0 && sub == "add" {
		email = strings.TrimSpace(args[0])
		if !linkEmail.MatchString(email) {
			return fmt.Errorf("%q is not an email address", args[0])
		}
	} else if len(args) > 0 {
		n, err := strconv.Atoi(args[0])
		if err != nil || n < 1 {
			return fmt.Errorf("%q is not a sign-in number (see `claude-web list`)", args[0])
		}
		slot = n
	}
	browser, site := paths.Browser(a.Home), paths.ClaudeSite(a.Home)
	switch sub {
	case "add":
		p, err := accountusage.AddClaudeProfile(browser, email, passkeys)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "Claude sign-in #%d: a browser window is open; it says which account to sign in as.\n", p.Slot)
		fmt.Fprintln(a.Out, "It is a browser profile of the collector's own, apart from your everyday browser, so it holds")
		fmt.Fprintln(a.Out, "no saved passwords: choose \"Continue with email\" and type the code Claude sends. Once you are")
		fmt.Fprintln(a.Out, "signed in, the app takes the window to the usage page and reads it there; close it whenever you like.")
		fmt.Fprintln(a.Out, "From then on the collector opens that account's usage page about once an hour, out of sight,")
		fmt.Fprintln(a.Out, "and reads the limit resets it holds. It clicks nothing and never uses a reset.")
		fmt.Fprintln(a.Out, "For another account, run `claude-web add EMAIL` again (here or on any other machine).")
		return nil
	case "login":
		if slot == 0 {
			slot = 1
		}
		if err := accountusage.SignInClaudeProfile(browser, slot, passkeys); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "Claude sign-in #%d: the window is open. Once you are signed in, the app reads it there.\n", slot)
		return nil
	case "usage":
		if slot == 0 {
			return errors.New("usage: claude-web usage N (see `claude-web list`)")
		}
		if _, err := accountusage.OpenClaudeUsageSlot(browser, slot, a.Now()); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "Claude sign-in #%d: its usage page is open; the app reads it there.\n", slot)
		return nil
	case "remove":
		if slot == 0 {
			return errors.New("usage: claude-web remove N (see `claude-web list`)")
		}
		if err := accountusage.RemoveClaudeProfile(browser, site, slot, a.Now()); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "Claude sign-in #%d removed, with its browser profile.\n", slot)
		return nil
	case "read":
		ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		for _, p := range accountusage.ClaudeProfiles(browser) {
			if slot != 0 && p.Slot != slot {
				continue
			}
			if _, err := accountusage.RefreshClaudeWeb(ctx, p.Dir, site, a.Now()); err != nil {
				fmt.Fprintf(a.Out, "#%d: %v\n", p.Slot, err)
			}
		}
		return a.claudeWebList()
	default:
		return a.claudeWebList()
	}
}

// claudeWebList prints each sign-in, its account and its last reading.
func (a *App) claudeWebList() error {
	profiles := accountusage.ClaudeProfiles(paths.Browser(a.Home))
	if len(profiles) == 0 {
		fmt.Fprintln(a.Out, "No Claude sign-ins here. `claude-web add` opens a window to sign one in.")
		return nil
	}
	readings := accountusage.ReadClaudeWeb(paths.ClaudeSite(a.Home))
	for _, p := range profiles {
		who := p.Email
		if who == "" {
			who = "not signed in yet"
		}
		fmt.Fprintf(a.Out, "#%d  %s  %s\n", p.Slot, who, readerLine(p, a.Now()))
		for _, r := range readings {
			if r.AccountUUID != p.AccountUUID || r.Reader == accountusage.ReaderRemoved {
				continue
			}
			held := 0
			for _, x := range r.Resets {
				if x.Count == 0 {
					continue
				}
				held++
				by := ""
				if x.ExpiresAt != nil {
					by = ", use by " + x.ExpiresAt.Local().Format("2 Jan 2006 15:04")
				}
				fmt.Fprintf(a.Out, "      %d %s reset%s%s\n", x.Count, x.Kind, plural(x.Count), by)
			}
			if held == 0 {
				fmt.Fprintln(a.Out, "      no unused limit resets")
			}
		}
	}
	return nil
}

func readerLine(p accountusage.ClaudeProfile, now time.Time) string {
	switch {
	case p.InUse && !p.ReadAt.IsZero():
		// The app reads an open window there (collector 0.4.44, hourly
		// since 0.4.46): nothing to close.
		return "(window open, read " + p.ReadAt.Local().Format("2 Jan 15:04") + "; the app reads it there)"
	case p.InUse:
		return "(window open: the app reads it there once claude.ai is signed in)"
	case p.State == accountusage.ReaderSignedOut && p.Email == "":
		return fmt.Sprintf("(sign in: `claude-web login %d`)", p.Slot)
	case p.State == accountusage.ReaderSignedOut:
		return fmt.Sprintf("(signed out since %s: `claude-web login %d`)", p.AttemptAt.Local().Format("2 Jan 15:04"), p.Slot)
	case p.State == "error":
		return fmt.Sprintf("(last try %s failed: %s)", p.AttemptAt.Local().Format("2 Jan 15:04"), p.Error)
	case !p.ReadAt.IsZero():
		return "(read " + p.ReadAt.Local().Format("2 Jan 15:04") + ")"
	}
	return "(not read yet)"
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// claudeSignIns is the settings page's view of the owner's Chrome here,
// where claude.ai and the Console are signed in and read (collector 0.4.59;
// owner direction 2026-12-07: "main profile only"): how the link to it
// stands, the accounts it is signed in to, and the resets held.
type claudeSignIns struct {
	// Chrome is "ok", "off" (its remote debugging is off), "asking" or
	// "refused".
	Chrome  string `json:"chrome"`
	Web     string `json:"web,omitempty"`
	Console string `json:"console,omitempty"`
	ReadAt  string `json:"readAt,omitempty"`
	Error   string `json:"error,omitempty"`
	Resets  string `json:"resets,omitempty"`
}

var chromeStateNames = map[tray.ChromeState]string{tray.ChromeOK: "ok", tray.ChromeOff: "off", tray.ChromeAsking: "asking", tray.ChromeRefused: "refused", tray.ChromeLost: "lost"}

func (a *App) claudeSignIns() claudeSignIns {
	m := accountusage.ReadMainChrome(paths.MainChrome(a.Home))
	v := claudeSignIns{Chrome: chromeStateNames[chromeState(paths.ChromeLink(a.Home))], Error: m.Error, ReadAt: rfc(m.ReadAt)}
	if m.Web == accountusage.ReaderOK {
		v.Web = m.Email
		var held []string
		for _, r := range accountusage.ReadClaudeWeb(paths.ClaudeSite(a.Home)) {
			if r.AccountUUID != m.Account || r.Reader == accountusage.ReaderRemoved {
				continue
			}
			for _, k := range r.Resets {
				if k.Count > 0 {
					held = append(held, fmt.Sprintf("%d %s", k.Count, k.Kind))
				}
			}
		}
		v.Resets = "no unused limit resets"
		if len(held) > 0 {
			v.Resets = strings.Join(held, ", ")
		}
	}
	if m.Console == accountusage.ConsoleOK {
		v.Console = m.ConsoleEmail
	}
	return v
}

// chromeFastFile marks a sign-in opened in Chrome by another process (a
// dashboard link, the settings page): the app reads Chrome every few
// seconds for chromeFastFor after its time.
func chromeFastFile(home string) string { return filepath.Join(paths.Quota(home), "chrome-fast") }

// markChromeFast says a sign-in was just opened in Chrome.
func (a *App) markChromeFast() {
	os.MkdirAll(paths.Quota(a.Home), 0o700)
	os.WriteFile(chromeFastFile(a.Home), []byte(time.Now().UTC().Format(time.RFC3339)), 0o600)
}

// claudeSignInAction is the settings page's buttons: claude.ai's sign-in
// (or its usage page when Chrome here is signed in there), the Console's
// (or its billing page), and Chrome's remote-debugging switch (or Chrome
// asked again after a refusal), each opened in Chrome here.
func (a *App) claudeSignInAction(action string) error {
	m := accountusage.ReadMainChrome(paths.MainChrome(a.Home))
	address, fast := "", false
	switch action {
	case "web":
		address, fast = accountusage.ClaudeWebLoginPage(), true
		if m.Web == accountusage.ReaderOK {
			address, fast = accountusage.ClaudeWebUsagePage(), false
		}
	case "console":
		address, fast = accountusage.ClaudeConsoleLoginPage(), true
		if m.Console == accountusage.ConsoleOK {
			address, fast = accountusage.ClaudeConsoleBillingPage(), false
		}
	case "chrome":
		if s := chromeState(paths.ChromeLink(a.Home)); s == tray.ChromeRefused || s == tray.ChromeLost {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			return accountusage.StartChromeLink(exe, a.Home, paths.ChromeLink(a.Home), true)
		}
		address = accountusage.ChromeDebugSwitch
	default:
		return errors.New("unknown action")
	}
	if err := accountusage.OpenInChrome(address); err != nil {
		return err
	}
	if fast {
		a.markChromeFast()
	}
	return nil
}
