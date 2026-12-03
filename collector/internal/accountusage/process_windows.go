package accountusage

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func hideCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

// profileInUse reports whether a browser is running on profile: the browser
// holds a file named lockfile there, which nothing else can then open.
func profileInUse(profile string) bool {
	f, err := os.OpenFile(filepath.Join(profile, "lockfile"), os.O_RDWR, 0)
	if err == nil {
		f.Close()
		return false
	}
	return !errors.Is(err, os.ErrNotExist)
}

// stillActive is GetExitCodeProcess's answer for a process that runs.
const stillActive = 259

// ourBrowser reports whether process r.Pid is still the browser a reading
// started: the same program, started when the reading started it (a process
// number alone may have been given to another program since).
func ourBrowser(_ string, r readerPid) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(r.Pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil || code != stillActive {
		return false
	}
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return false
	}
	if !strings.EqualFold(filepath.Clean(windows.UTF16ToString(buf[:n])), filepath.Clean(r.Exe)) {
		return false
	}
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return false
	}
	at := time.Unix(0, created.Nanoseconds())
	return !at.Before(r.Started.Add(-2*time.Second)) && at.Before(r.Started.Add(30*time.Second))
}

// endProcess ends process pid and waits (up to 5 s) until it has.
func endProcess(pid int) {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	if windows.TerminateProcess(h, 1) == nil {
		windows.WaitForSingleObject(h, 5000)
	}
}

// bindToCollector puts the hidden browser in a job that Windows ends when
// the job's last handle closes: this process holds it, so the browser ends
// with the collector however the collector ends. release closes it once the
// browser has exited (ending any of its helpers still running). A browser
// that cannot be bound runs unbound: freeProfile still ends it later.
func bindToCollector(p *os.Process) (release func()) {
	none := func() {}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return none
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return none
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(p.Pid))
	if err != nil {
		windows.CloseHandle(job)
		return none
	}
	defer windows.CloseHandle(h)
	if windows.AssignProcessToJobObject(job, h) != nil {
		windows.CloseHandle(job)
		return none
	}
	return func() { windows.CloseHandle(job) }
}
