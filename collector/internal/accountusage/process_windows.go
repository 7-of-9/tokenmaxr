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

var procPostMessageW = windows.NewLazySystemDLL("user32.dll").NewProc("PostMessageW")

// closeBrowserWindows asks the browser holding profile to close its windows,
// as their close boxes would (WM_CLOSE to each of its top-level windows), so
// it ends as it ends for the owner. It reports whether it found any; the
// caller waits for the profile to be let go.
func closeBrowserWindows(profile string) bool {
	pids := browsersOn(profile)
	if len(pids) == 0 {
		return false
	}
	var found []windows.HWND
	cb := syscall.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(h, &pid); err == nil && pids[pid] && windows.IsWindowVisible(h) {
			found = append(found, h)
		}
		return 1
	})
	windows.EnumWindows(cb, nil)
	const wmClose = 0x0010
	for _, h := range found {
		procPostMessageW.Call(uintptr(h), wmClose, 0, 0)
	}
	return len(found) > 0
}

// browsersOn is the browser processes started on profile (its main process,
// not its helpers: no --type switch), by their command lines.
func browsersOn(profile string) map[uint32]bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	out := map[uint32]bool{}
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err := windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if browserOn(commandLine(e.ProcessID), profile) {
			out[e.ProcessID] = true
		}
	}
	return out
}

// browserOn reports whether command line cmd starts a browser's main
// process on profile: its --user-data-dir is that folder (not one whose name
// starts with it, as claude-2 with claude) and it has no --type switch.
func browserOn(cmd, profile string) bool {
	cmd = strings.ToLower(cmd)
	want := strings.ToLower("--user-data-dir=" + filepath.Clean(profile))
	i := strings.Index(cmd, want)
	if i < 0 || strings.Contains(cmd, "--type=") {
		return false
	}
	rest := cmd[i+len(want):]
	return rest == "" || rest[0] == '"' || rest[0] == ' '
}

// commandLine is process pid's command line ("" when it cannot be read).
func commandLine(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]byte, 8192)
	for range 2 {
		var n uint32
		err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)), &n)
		if err == nil {
			return (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).String()
		}
		if err != windows.STATUS_INFO_LENGTH_MISMATCH || n == 0 || n > 1<<20 {
			return ""
		}
		buf = make([]byte, n)
	}
	return ""
}

// detachCommand starts cmd apart from this process: no window, its own
// process group, and out of this process's job where the job allows it, so
// it outlives the app (the Chrome link).
func detachCommand(cmd *exec.Cmd, leaveJob bool) {
	const breakaway, newGroup = 0x01000000, 0x00000200
	flags := uint32(0x08000000 | newGroup)
	if leaveJob {
		flags |= breakaway
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: flags}
}

// pidRunning reports whether process pid runs.
func pidRunning(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	return windows.GetExitCodeProcess(h, &code) == nil && code == stillActive
}
