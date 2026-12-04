package accountusage

import (
	"os"
	"path/filepath"
	"strings"
)

// Passkeys in the sign-in window (owner report 2026-12-04: signing in with
// Apple in the collector's window, Windows asked to "insert your security
// key into the USB port", with no other choice).
//
// A sign-in page that offers a passkey hands the request to the system. A
// passkey kept on a phone reaches a computer over Bluetooth; on a computer
// with no working Bluetooth, and no passkey of its own for that site,
// Windows has only a USB security key left to ask for. The collector's
// profile holds no passkeys, so there the offer leads nowhere: the sign-in
// window is then started with the browser's passkey interface switched off
// (hidePasskeysArg), and sign-in pages that look for it before offering a
// passkey (Apple's and Google's do) ask for the password instead. The code
// or approval that follows still goes to the phone.
//
// It is a switch of the browser's process, so a window already open keeps
// the way it was started; passkeyFile records that for the page to say.

// hidePasskeysArg starts a Chromium browser without the passkey interface
// (PublicKeyCredential) that pages test for.
const hidePasskeysArg = "--disable-blink-features=WebAuth"

// passkeyFile, in a profile, says its open window was started without
// passkeys.
const passkeyFile = "tokenmaxr-passkeys-off"

// phonePasskeys reports whether a passkey kept on a phone can be used on
// this machine (a variable for tests).
var phonePasskeys = phonePasskeysHere

// passkeyNote is what the sign-in page says about passkeys.
type passkeyNote int

const (
	// passkeysOffered: the window is an ordinary browser's; nothing to say.
	passkeysOffered passkeyNote = iota
	// passkeysHidden: the window offers no passkeys, and why.
	passkeysHidden
	// passkeysReopen: the window is open from before and has to be closed
	// and opened again to change.
	passkeysReopen
)

// passkeyPlan decides how a sign-in window is started and what its page
// says: hide, whether a new window gets hidePasskeysArg. keep (the owner
// asked for passkeys) and a machine that can use a phone's leave the
// browser as it is. open is whether a window of the profile is open
// already, hidden how that one was started.
func passkeyPlan(keep, phone, open, hidden bool) (hide bool, note passkeyNote) {
	hide = !keep && !phone
	switch {
	case open && hidden != hide:
		return hide, passkeysReopen
	case hide:
		return true, passkeysHidden
	}
	return false, passkeysOffered
}

// windowHidesPasskeys reports how profile's open window was started.
func windowHidesPasskeys(profile string) bool {
	_, err := os.Stat(filepath.Join(profile, passkeyFile))
	return err == nil
}

// notePasskeys records how a new window of profile is started.
func notePasskeys(profile string, hidden bool) {
	f := filepath.Join(profile, passkeyFile)
	if !hidden {
		os.Remove(f)
		return
	}
	os.WriteFile(f, []byte("this profile's sign-in window was started with "+hidePasskeysArg+"\n"), 0o600)
}

// passkeyHTML is the sign-in page's section for note (slot numbers the
// command that asks for passkeys).
func passkeyHTML(note passkeyNote, slot string) string {
	switch note {
	case passkeysHidden:
		return strings.ReplaceAll(passkeysHiddenHTML, "{{SLOT}}", slot)
	case passkeysReopen:
		return passkeysReopenHTML
	}
	return ""
}

const passkeysHiddenHTML = `
  <h2>This window offers no passkeys</h2>
  <p>A passkey kept on a phone ("Sign in with iPhone", "Use a phone or tablet") needs Bluetooth on the computer, and Windows finds none that works here. Asked for a passkey, it could only say "Insert your security key into the USB port". So this window leaves passkeys out: the sign-in page asks for the password instead, and the code or approval still goes to your phone.</p>
  <p class="small">If you do sign in with a USB security key or Windows Hello, open this window with <code>tokenmaxr claude-web login --passkeys {{SLOT}}</code>.</p>`

const passkeysReopenHTML = `
  <h2>Close this window, then open it again</h2>
  <p>How this window handles passkeys has changed since it was opened, and a browser keeps the way it was started. Close every window of it, then use the same button again.</p>`
