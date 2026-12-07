package app

import (
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
	"github.com/7-of-9/tokenmaxr/collector/internal/tray"
)

// The Settings section of the popup and the main window (tray.SettingsRows):
// the basic settings in the app's own sheet (owner direction 2026-10-05:
// "basic settings part of the main ui", "advanced in webpage - ok"). Its
// open state is the app's, so the popup and the window show it alike.
// Connect GitHub… and Advanced… open the settings page in the browser; a
// headless app (no UI) has only the page.

// settingsAct runs a Settings section row (Desktop.Click). It reports
// whether act was one.
func (d *Desktop) settingsAct(act tray.Action) bool {
	var err error
	switch act {
	case tray.ActSettings:
		d.setSettingsOpen(true)
		return true
	case tray.ActSettingsToggle:
		d.mu.Lock()
		open := !d.settingsOpen
		d.mu.Unlock()
		d.setSettingsOpen(open)
		return true
	case tray.ActTrayOnly:
		var cfg store.Config
		if cfg, err = retryRead(store.LoadConfig, d.a.Home); err == nil {
			var restart bool
			if restart, err = d.settingsPage().saveAppOptions(!cfg.TrayOnly); err == nil && restart {
				d.restartFor("display mode changed in settings")
				return true
			}
		}
	case tray.ActStopPublishingNow:
		// The row's second click was the confirmation.
		if err = d.a.GitHubLogout(); err == nil {
			d.a.Log.Printf("settings: stopped publishing to GitHub")
			d.load(nil)
			d.Sync()
		}
	case tray.ActConnectGitHub:
		err = d.openSettingsAt("github")
	case tray.ActAdvanced:
		err = d.openSettingsAt("advanced")
	default:
		return false
	}
	msg := ""
	if err != nil {
		msg = err.Error()
		d.a.Log.Printf("app: settings: %v", err)
	}
	d.mu.Lock()
	d.settingsErr = msg
	d.mu.Unlock()
	d.Refresh()
	return true
}

// setSettingsOpen opens or closes the section (and drops its last error).
func (d *Desktop) setSettingsOpen(open bool) {
	d.mu.Lock()
	d.settingsOpen, d.settingsErr = open, ""
	d.mu.Unlock()
	d.Refresh()
}

// showSettings opens the section and shows it: the main window, or tray
// only the popup (Settings… from another process: `tokenmaxr settings`).
// Without a UI it opens the settings page.
func (d *Desktop) showSettings() {
	d.mu.Lock()
	hasUI, u := d.hasUI, d.ui
	d.mu.Unlock()
	if !hasUI {
		if err := d.openSettingsAt(""); err != nil {
			d.a.Log.Printf("app: settings: %v", err)
		}
		return
	}
	d.a.markFirstRunSettings()
	d.setSettingsOpen(true)
	d.draw() // open before it shows
	u.ShowWindow()
}

// settingsState is the section's state for the view: with what Stop
// publishing does to the fleet, as the settings page's confirm says it.
func (d *Desktop) settingsState(cfg *store.Config, sec store.Secrets) tray.SettingsState {
	s := tray.SettingsState{TrayOnly: cfg.TrayOnly, CanSwitch: d.hasUI, Tray: trayName()}
	if githubEnabled(cfg, sec) {
		s.Adopted = cfg.GitHub.Adopted
		s.SharesWithFleet = !s.Adopted && serverOn(cfg, sec) && cfg.GitHub.SharesWithFleet()
	}
	return s
}

// webAct runs a row of the Claude accounts section (Desktop.Click): its
// heading opens and closes it; an account's row opens claude.ai for that
// account here: its own window on the usage page where it is read here,
// else its sign-in window; its API cell opens the Console: the billing page,
// or its sign-in when no machine is signed in to the Console for it. It
// reports whether act was one.
func (d *Desktop) webAct(act tray.Action) bool {
	if act == tray.ActWebToggle {
		d.mu.Lock()
		d.webClosed, d.webErr = !d.webClosed, ""
		d.mu.Unlock()
		d.Refresh()
		return true
	}
	if i, ok := act.OthersToggle(); ok {
		d.mu.Lock()
		if i < len(d.in.Web.Others) {
			if d.othersOpen == nil {
				d.othersOpen = map[string]bool{}
			}
			p := d.in.Web.Others[i].Provider
			d.othersOpen[p] = !d.othersOpen[p]
		}
		d.mu.Unlock()
		d.Refresh()
		return true
	}
	i, web := act.WebSignIn()
	j, console := act.Console()
	if !web && !console {
		return false
	}
	if console {
		i = j
	}
	// The row is found by what it showed when it was clicked: the list may
	// have been read again since.
	d.mu.Lock()
	var acc webAccount
	found := false
	if rows := d.view.Web.Accounts; i < len(rows) {
		for _, w := range d.web {
			if w.Name == rows[i].Name {
				acc, found = w, true
				break
			}
		}
	}
	d.mu.Unlock()
	if !found {
		return true
	}
	msg := ""
	switch {
	case console && acc.Summary.ConsoleSignIn:
		// No machine is signed in to the Console for it: a window here to
		// sign in there (the account's own where it is read here).
		if err := d.a.consoleSignIn(acc.Email, acc.Line, "the app's window"); err != nil {
			msg = "The sign-in window did not open: " + err.Error()
			d.a.Log.Printf("app: console sign-in: %v", err)
		}
	case console:
		if err := d.a.openConsoleBilling(acc.Email, acc.Line, "the app's window"); err != nil {
			msg = "The Console's window did not open: " + err.Error()
			d.a.Log.Printf("app: console billing window: %v", err)
		}
	case acc.CanOpen():
		// Read here: the account's own window, on its usage page.
		if err := d.a.openClaudeUsage(acc.Acct, false, "the app's window"); err != nil {
			msg = "The account's window did not open: " + err.Error()
			d.a.Log.Printf("app: claude usage window: %v", err)
		}
	default:
		// Not read here (read on another machine, or nowhere): its sign-in
		// window here, which goes on to the usage page once signed in.
		if err := d.a.signInClaude(acc.Email, acc.Line, "the app's window"); err != nil {
			msg = "The sign-in window did not open: " + err.Error()
			d.a.Log.Printf("app: claude sign-in: %v", err)
		}
	}
	d.mu.Lock()
	d.webErr = msg
	d.mu.Unlock()
	d.load(nil)
	d.Refresh()
	return true
}
