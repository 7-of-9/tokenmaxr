//go:build windows

package dictation

import (
	"syscall"
	"unsafe"
)

var getSystemPowerStatus = syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemPowerStatus")

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

// OnBattery reports whether the machine runs on its battery now.
func OnBattery() bool {
	var s systemPowerStatus
	r, _, _ := getSystemPowerStatus.Call(uintptr(unsafe.Pointer(&s)))
	return r != 0 && s.ACLineStatus == 0
}
