//go:build windows

package main

import (
	"fmt"

	"golang.org/x/sys/windows"

	"github.com/7-of-9/tokenmaxr/collector/internal/buildinfo"
)

// desktopSession: any interactive session; session 0 is services.
func desktopSession() bool {
	var id uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &id) != nil {
		return true
	}
	return id != 0
}

// showError tells the owner what went wrong with a link the system handed
// over in a message box, since tokenmaxrw.exe has no console (run's error
// line says it too).
func showError(err error) {
	text, e := windows.UTF16PtrFromString(fmt.Sprintf("The Claude sign-in window could not be opened:\n\n%v", err))
	if e != nil {
		return
	}
	caption, _ := windows.UTF16PtrFromString(buildinfo.Product)
	windows.MessageBox(0, text, caption, windows.MB_OK|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND|windows.MB_TOPMOST)
}
