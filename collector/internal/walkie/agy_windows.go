package walkie

import (
	"strings"

	"golang.org/x/sys/windows"
)

// lockHeld reports whether a process holds a lock on the file: agy locks its presence file for as long as the
// conversation is open. Taking the lock ourselves, without waiting, fails while agy has it; a lock we get is given
// back at once.
func lockHeld(path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return err == windows.ERROR_SHARING_VIOLATION
	}
	defer windows.CloseHandle(h)
	var ol windows.Overlapped
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol); err != nil {
		return true
	}
	_ = windows.UnlockFileEx(h, 0, 1, 0, &ol)
	return false
}

type agyProc struct {
	Pid     int
	StartMs int64
}

// agyProcesses lists the running agy processes and when each started.
func agyProcesses() []agyProc {
	_, exe := processes()
	var out []agyProc
	for pid, name := range exe {
		if strings.EqualFold(name, "agy.exe") {
			// created() is in 100 ns since 1601
			out = append(out, agyProc{Pid: pid, StartMs: created(uint32(pid))/10000 - 11644473600000})
		}
	}
	return out
}
