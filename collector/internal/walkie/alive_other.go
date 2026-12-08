//go:build !windows

package walkie

import (
	"os"
	"syscall"
)

// pidRunning reports whether process pid runs.
func pidRunning(pid int) bool {
	p, err := os.FindProcess(pid)
	return err == nil && p.Signal(syscall.Signal(0)) == nil
}
