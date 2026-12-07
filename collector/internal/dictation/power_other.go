//go:build !windows && !darwin

package dictation

// OnBattery reports whether the machine runs on its battery now: no
// dictation app's archive is read on other systems.
func OnBattery() bool { return false }
