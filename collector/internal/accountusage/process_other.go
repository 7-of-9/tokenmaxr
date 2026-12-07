//go:build !windows

package accountusage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func hideCommand(cmd *exec.Cmd) {}

// lockHolder is the process that holds profile: the browser keeps a link
// named SingletonLock there, to "<host>-<its process id>". 0 when none runs.
func lockHolder(profile string) int {
	target, err := os.Readlink(filepath.Join(profile, "SingletonLock"))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(target[strings.LastIndex(target, "-")+1:])
	if err != nil || pid <= 0 {
		return 0
	}
	p, err := os.FindProcess(pid)
	if err != nil || p.Signal(syscall.Signal(0)) != nil {
		return 0
	}
	return pid
}

// profileInUse reports whether a browser is running on profile.
func profileInUse(profile string) bool { return lockHolder(profile) != 0 }

// ourBrowser reports whether the browser holding profile is the one a
// reading started.
func ourBrowser(profile string, r readerPid) bool {
	return lockHolder(profile) == r.Pid
}

// endProcess asks process pid to end, then ends it.
func endProcess(pid int) {
	p, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	p.Signal(syscall.SIGTERM)
	for i := 0; i < 20; i++ {
		if p.Signal(syscall.Signal(0)) != nil {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	p.Kill()
}

// bindToCollector binds nothing here: freeProfile ends a browser left over.
func bindToCollector(*os.Process) func() { return func() {} }

// closeBrowserWindows asks the browser holding profile to quit (SIGTERM, as
// the system does at log-out). It reports whether one was running.
func closeBrowserWindows(profile string) bool {
	pid := lockHolder(profile)
	if pid == 0 {
		return false
	}
	return syscall.Kill(pid, syscall.SIGTERM) == nil
}

// detachCommand starts cmd in a session of its own, so it outlives the app
// (the Chrome link).
func detachCommand(cmd *exec.Cmd, _ bool) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// pidRunning reports whether process pid runs.
func pidRunning(pid int) bool {
	p, err := os.FindProcess(pid)
	return err == nil && p.Signal(syscall.Signal(0)) == nil
}
