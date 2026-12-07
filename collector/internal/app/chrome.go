package app

// The owner's own Chrome as the place claude.ai and the Console are signed
// in and read (owner direction 2026-12-07: "drop this Chrome profile per
// account idea ... main profile only"): the app keeps this machine's link to
// it (accountusage.StartChromeLink), shows how it stands under the Claude
// accounts, and opens the sign-ins and pages a click asks for in a tab of
// it (accountusage.OpenInChrome).

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/7-of-9/tokenmaxr/collector/internal/accountusage"
	"github.com/7-of-9/tokenmaxr/collector/internal/paths"
	"github.com/7-of-9/tokenmaxr/collector/internal/store"
	"github.com/7-of-9/tokenmaxr/collector/internal/tray"
)

// chromeWatchEvery is how often the app looks at the link; chromeFastEvery
// how often it reads Chrome for chromeFastFor after a sign-in opened there
// from the app, so the sign-in shows at once.
const (
	chromeWatchEvery = 3 * time.Second
	chromeFastEvery  = 15 * time.Second
	chromeFastFor    = 10 * time.Minute
)

// chromeState is how the link of file stands, for the section's notice.
func chromeState(file string) tray.ChromeState {
	l := accountusage.ChromeLinkStatus(file)
	switch {
	case l.State == accountusage.LinkOpen:
		return tray.ChromeOK
	case l.State == accountusage.LinkAsking:
		return tray.ChromeAsking
	}
	address, err := accountusage.ChromeDebugAddress()
	switch {
	case err != nil:
		return tray.ChromeOff
	case l.State == accountusage.LinkRefused && l.Chrome == address:
		return tray.ChromeRefused
	case l.Lost(address):
		return tray.ChromeLost
	case l.State == accountusage.LinkClosed && l.Chrome == address:
		// Nothing listened at Chrome's address: Chrome quit and left its
		// file (a new start writes a new one), or its switch is off.
		return tray.ChromeOff
	}
	return tray.ChromeOK // about to start
}

// chromeHere is this machine's name, the accounts its Chrome is signed in to
// on claude.ai and the Console, and how its link stands.
func (d *Desktop) chromeHere() (here, web, console string, state tray.ChromeState) {
	if cfg, err := store.LoadConfig(d.a.Home); err == nil {
		here = strings.TrimSpace(cfg.MachineLabel)
	}
	m := accountusage.ReadMainChrome(paths.MainChrome(d.a.Home))
	if m.Web == accountusage.ReaderOK {
		web = m.Email
	}
	if m.Console == accountusage.ConsoleOK {
		console = m.ConsoleEmail
	}
	return here, web, console, chromeState(paths.ChromeLink(d.a.Home))
}

// startChromeLink starts the link for the Chrome running now unless one
// runs (again: also after a refusal for it).
func (d *Desktop) startChromeLink(again bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return accountusage.StartChromeLink(exe, d.a.Home, paths.ChromeLink(d.a.Home), again)
}

// watchChrome keeps the link: started when Chrome runs with its remote-
// debugging switch on and no link runs for it (Chrome then asks once),
// read at once when it opens, redrawn when it changes; and Chrome read
// every chromeFastEvery while d.chromeFast says so.
func (d *Desktop) watchChrome() {
	t := time.NewTicker(chromeWatchEvery)
	defer t.Stop()
	file := paths.ChromeLink(d.a.Home)
	was, wasOpen := tray.ChromeState(-1), false
	var fastAt time.Time
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-t.C:
		}
		d.startChromeLink(false)
		state := chromeState(file)
		open := accountusage.ChromeLinkStatus(file).State == accountusage.LinkOpen
		if open && !wasOpen {
			d.a.Log.Printf("claude-web: the link to Chrome is open; claude.ai and the Console are read there")
			d.readChrome()
		}
		if state != was {
			switch state {
			case tray.ChromeAsking:
				d.a.Log.Printf("claude-web: Chrome asks to allow the link to it")
			case tray.ChromeRefused:
				d.a.Log.Printf("claude-web: the link to Chrome was not allowed")
			case tray.ChromeLost:
				d.a.Log.Printf("claude-web: the link to Chrome ended")
			case tray.ChromeOff:
				d.a.Log.Printf("claude-web: Chrome's remote debugging is off here (or Chrome is not running)")
			}
			d.load(nil)
			d.Refresh()
		}
		was, wasOpen = state, open
		fast := time.Now().UnixNano() < d.chromeFast.Load()
		if info, err := os.Stat(chromeFastFile(d.a.Home)); err == nil && time.Since(info.ModTime()) < chromeFastFor {
			fast = true // opened from a dashboard link or the settings page
		}
		if open && fast && time.Since(fastAt) >= chromeFastEvery {
			fastAt = time.Now()
			d.readChrome()
		}
	}
}

// readChrome reads the owner's Chrome now and, when what it is signed in
// to has changed, sends the rows up and redraws.
func (d *Desktop) readChrome() {
	file := paths.MainChrome(d.a.Home)
	before := accountusage.ReadMainChrome(file)
	ctx, cancel := context.WithTimeout(d.ctx, 100*time.Second)
	defer cancel()
	after, err := accountusage.RefreshMainChrome(ctx, paths.ChromeLink(d.a.Home), file, paths.ClaudeSite(d.a.Home), d.a.Now())
	if err != nil && after.Error != before.Error {
		d.a.Log.Printf("claude-web: Chrome could not be read: %v", err)
	}
	if after.Web != before.Web || after.Account != before.Account || after.Console != before.Console || after.ConsoleAccount != before.ConsoleAccount {
		d.a.Log.Printf("claude-web: Chrome here: claude.ai %s, the Console %s", orNone(after.Web), orNone(after.Console))
		d.limits.due()
		d.requestTick(tickPlain)
		d.load(nil)
		d.Refresh()
	}
}

func orNone(s string) string {
	if s == "" {
		return "not known"
	}
	return s
}

// openInChrome opens address in a tab of the owner's Chrome from the app's
// window; fast: a sign-in, so Chrome is read every few seconds for a while.
func (d *Desktop) openInChrome(address, what string, fast bool) string {
	if err := accountusage.OpenInChrome(address); err != nil {
		d.a.Log.Printf("app: %s: %v", what, err)
		return "Chrome did not open " + what + ": " + err.Error()
	}
	d.a.Log.Printf("claude-web: %s opened in Chrome from the app's window", what)
	if fast {
		d.chromeFast.Store(time.Now().Add(chromeFastFor).UnixNano())
	}
	return ""
}
