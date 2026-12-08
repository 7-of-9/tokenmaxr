//go:build !windows

package walkie

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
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

var psLine = regexp.MustCompile(`^\s*(\d+)\s+(\d+)\s+(\S+)\s+(.*)$`)

// childShells lists, for each of pids, the commands it runs in shells of its own: children running Claude Code's
// shell wrapper (background commands, monitors and the main thread's current command).
func childShells(pids []int) map[int][]Shell {
	out := map[int][]Shell{}
	want := map[int]bool{}
	for _, p := range pids {
		want[p] = true
	}
	b, err := exec.Command("ps", "-A", "-ww", "-o", "pid=,ppid=,etime=,command=").Output()
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(b), "\n") {
		m := psLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		ppid, _ := strconv.Atoi(m[2])
		if !want[ppid] {
			continue
		}
		cmd, ok := shellCommand(m[4])
		if !ok {
			continue
		}
		pid, _ := strconv.Atoi(m[1])
		out[ppid] = append(out[ppid], Shell{Pid: pid, Secs: etimeSecs(m[3]), Cmd: cmd})
	}
	return out
}

// etimeSecs reads ps's elapsed time: [[dd-]hh:]mm:ss.
func etimeSecs(s string) int64 {
	var days int64
	if i := strings.Index(s, "-"); i >= 0 {
		days, _ = strconv.ParseInt(s[:i], 10, 64)
		s = s[i+1:]
	}
	var secs int64
	for _, part := range strings.Split(s, ":") {
		n, _ := strconv.ParseInt(part, 10, 64)
		secs = secs*60 + n
	}
	return days*86400 + secs
}

const psStart = "Mon Jan _2 15:04:05 2006"

// sameProcesses drops a session whose process id now belongs to another
// process (the session died with its registry file left behind, and the id
// was given out again): Claude Code records when its process started, and ps
// says when the one with that id did. A session is dropped only when both
// times read and differ; anything unclear keeps it.
func sameProcesses(regs []registry) []registry {
	args := []string{"-o", "pid=,lstart="}
	any := false
	for _, r := range regs {
		if r.ProcStart != "" {
			args = append(args, "-p", strconv.Itoa(r.Pid))
			any = true
		}
	}
	if !any {
		return regs
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", args...)
	cmd.Env = append(os.Environ(), "TZ=UTC", "LC_ALL=C")
	b, _ := cmd.Output()
	started := map[int]time.Time{}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) != 6 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		t, terr := time.Parse(psStart, strings.Join(f[1:], " "))
		if err == nil && terr == nil {
			started[pid] = t
		}
	}
	out := regs[:0:0]
	for _, r := range regs {
		want, err := time.Parse(psStart, strings.Join(strings.Fields(r.ProcStart), " "))
		got, ok := started[r.Pid]
		if err == nil && ok && (got.Sub(want) > 5*time.Second || want.Sub(got) > 5*time.Second) {
			continue
		}
		out = append(out, r)
	}
	return out
}
