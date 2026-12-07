package accountusage

// How a sign-in started from the dashboard stands, for the dashboard (owner
// report 2026-12-05: he signed in from the dashboard's button on one
// machine, refreshed, and the line still said "sign in", with no way to see
// why). A machine reports, on the line the button was on, until its profile
// reads that account and organisation: the window still open (the reading
// waits for it to close), closed and about to be read, closed without
// signing in to claude.ai, signed in to another account, or the reading
// stopped by claude.ai's browser check or another failure.

import (
	"strings"
	"time"
)

// The statuses of a reader row (limits.ReaderScope) beyond ReaderOK,
// ReaderSignedOut and ReaderRemoved: how a sign-in that has not read its
// line yet stands.
const (
	// ReaderWindowOpen: its sign-in window is open; the reading waits for
	// it to be closed.
	ReaderWindowOpen = "window-open"
	// ReaderReading: the window was closed; the reading is due.
	ReaderReading = "reading"
	// ReaderNotSignedIn: the window was closed without signing in to
	// claude.ai. No longer sent (collector 0.4.44: such a profile says
	// ReaderRemoved, it does not read the account) and left out when an
	// older collector sends it.
	ReaderNotSignedIn = "not-signed-in"
	// ReaderOtherAccount: the window was signed in to another account.
	ReaderOtherAccount = "wrong-account"
	// ReaderBlocked: claude.ai answered the reading with its browser check
	// ("Just a moment...") instead of the usage page.
	ReaderBlocked = "blocked"
	// ReaderFailed: the reading failed for another reason.
	ReaderFailed = "error"
)

// signInOpening is how long a window just asked for counts as open before
// the browser is seen holding its profile.
const signInOpening = 20 * time.Second

// browserCheckTitle is the title of claude.ai's browser check page (the
// reading's error names the page it was stuck on: whereStuck).
const browserCheckTitle = "Just a moment"

// SignInStatus says how p's sign-in stands for its dashboard line (p.For),
// with the time it is about, and whether there is anything to say: not
// when the dashboard named no line, nor once p reads that account (a
// reading of the line's organisation then speaks for it; hashOf hashes an
// account as the fleet does). ReaderRemoved says p reads the account but
// not the line's organisation.
func (p ClaudeProfile) SignInStatus(hashOf func(accountUUID string) string, now time.Time) (status string, at time.Time, ok bool) {
	// A window for a Console sign-in alone says nothing of claude.ai's.
	if !p.For.Complete() || hashOf == nil || p.ConsoleOnly {
		return "", time.Time{}, false
	}
	at = p.SignInAt
	if p.AttemptAt.After(at) {
		at = p.AttemptAt
	}
	pending := p.SignInAt.After(p.AttemptAt)
	switch {
	case pending && (p.InUse || now.Sub(p.SignInAt) < signInOpening):
		// Open for as long as it is: the time is now's, by the half hour,
		// so the row neither goes stale nor is sent each minute.
		if t := now.UTC().Truncate(30 * time.Minute); t.After(at) {
			at = t
		}
		return ReaderWindowOpen, at, true
	case pending:
		return ReaderReading, at, true
	case p.AccountUUID != "" && hashOf(p.AccountUUID) == p.For.Acct:
		for _, o := range p.Orgs {
			if hashOf("org|"+o) == p.For.Org {
				return "", time.Time{}, false
			}
		}
		if p.State == ReaderOK {
			return ReaderRemoved, at, true
		}
		return "", time.Time{}, false // the account's own readings say how it stands
	case p.AccountUUID != "":
		return ReaderOtherAccount, at, true
	case p.State == ReaderSignedOut:
		// Closed before the sign-in was done: this machine does not read
		// the account, and every machine says "sign in here" as for any
		// account nobody reads (owner report 2026-12-05: "What does not
		// signed in here mean? It should just say sign in here like all the
		// others"). Removed, not silent, so the row sent before is replaced.
		return ReaderRemoved, at, true
	case p.State == "error" && strings.Contains(p.Error, browserCheckTitle):
		return ReaderBlocked, at, true
	case p.State == "error":
		return ReaderFailed, at, true
	}
	return "", time.Time{}, false
}
