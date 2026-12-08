package walkie

import "golang.org/x/sys/windows"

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
