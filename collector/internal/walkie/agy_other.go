//go:build !windows

package walkie

import (
	"os"
	"syscall"
)

// lockHeld reports whether a process holds a lock on the file (agy's presence lock).
func lockHeld(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return true
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

type agyProc struct {
	Pid     int
	StartMs int64
}

// agyProcesses: not looked for here yet (agy runs on the Windows machines); the conversation shows without a tab.
func agyProcesses() []agyProc { return nil }

// commandLine is not read here (it tells whether agy skips permission prompts).
func commandLine(pid int) string { return "" }
