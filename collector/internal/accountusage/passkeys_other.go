//go:build !windows

package accountusage

// phonePasskeysHere: elsewhere the browser shows its own choices for a
// passkey (macOS adds the keychain's), with a way back; it is left as it is.
func phonePasskeysHere() bool { return true }
