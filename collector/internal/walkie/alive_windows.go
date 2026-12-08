package walkie

import (
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const stillActive = 259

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

// stopped: Windows has no suspended shells' jobs to tell apart.
func stopped(pids []int) map[int]bool { return map[int]bool{} }

// childShells lists, for each of pids, the commands it runs in shells of its own: Git Bash children running Claude
// Code's shell wrapper, and PowerShell children (its PowerShell tool).
func childShells(pids []int) map[int][]Shell {
	out := map[int][]Shell{}
	want := map[int]bool{}
	for _, p := range pids {
		want[p] = true
	}
	parent, exe := processes()
	for pid, pp := range parent {
		if !want[pp] {
			continue
		}
		name := strings.ToLower(exe[pid])
		line := commandLine(pid)
		var cmd string
		switch name {
		case "bash.exe", "sh.exe", "zsh.exe":
			c, ok := shellCommand(line)
			if !ok {
				continue
			}
			cmd = c
		case "powershell.exe", "pwsh.exe":
			cmd = clipText(line, 400)
		default:
			continue
		}
		var secs int64
		if c := created(uint32(pid)); c > 0 {
			ft := windows.Filetime{LowDateTime: uint32(c), HighDateTime: uint32(c >> 32)}
			secs = int64(time.Since(time.Unix(0, ft.Nanoseconds())).Seconds())
		}
		out[pp] = append(out[pp], Shell{Pid: pid, Secs: secs, Cmd: cmd})
	}
	return out
}

// commandLine is a process's command line (Windows 8.1 and later).
func commandLine(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]byte, 64<<10)
	var n uint32
	const processCommandLineInformation = 60
	if windows.NtQueryInformationProcess(h, processCommandLineInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)), &n) != nil {
		return ""
	}
	return windows.UTF16ToString((*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).Slice())
}

// sameProcesses keeps every session here (the check for a reused process id
// is made where ps gives a process's start in Claude Code's own format).
func sameProcesses(regs []registry) []registry { return regs }
