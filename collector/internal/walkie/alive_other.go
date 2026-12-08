//go:build !windows

package walkie

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// pidRunning reports whether process pid runs.
func pidRunning(pid int) bool {
	p, err := os.FindProcess(pid)
	return err == nil && p.Signal(syscall.Signal(0)) == nil
}

// stopped tells which of pids are suspended (Ctrl+Z: ps shows T). Such a
// session isn't what its tab shows; another runs on top of it, or none.
func stopped(pids []int) map[int]bool {
	out := map[int]bool{}
	if len(pids) == 0 {
		return out
	}
	args := []string{"-o", "pid=,stat="}
	for _, p := range pids {
		args = append(args, "-p", strconv.Itoa(p))
	}
	b, _ := exec.Command("ps", args...).Output()
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && strings.HasPrefix(f[1], "T") {
			if p, err := strconv.Atoi(f[0]); err == nil {
				out[p] = true
			}
		}
	}
	return out
}
