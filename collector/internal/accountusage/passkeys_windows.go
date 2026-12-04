package accountusage

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	bthprops                 = windows.NewLazySystemDLL("bthprops.cpl")
	pBluetoothFindFirstRadio = bthprops.NewProc("BluetoothFindFirstRadio")
	pBluetoothFindRadioClose = bthprops.NewProc("BluetoothFindRadioClose")
)

// phonePasskeysHere reports whether Windows has a Bluetooth radio, which a
// passkey kept on a phone needs. It is false only when Windows says there
// is none (no adapter, one that failed, or Bluetooth off); when it cannot be
// asked, the browser is left as it is.
func phonePasskeysHere() bool {
	if pBluetoothFindFirstRadio.Find() != nil || pBluetoothFindRadioClose.Find() != nil {
		return true
	}
	params := struct{ size uint32 }{4}
	var radio windows.Handle
	find, _, err := pBluetoothFindFirstRadio.Call(uintptr(unsafe.Pointer(&params)), uintptr(unsafe.Pointer(&radio)))
	if find == 0 {
		return err != windows.ERROR_NO_MORE_ITEMS
	}
	windows.CloseHandle(radio)
	pBluetoothFindRadioClose.Call(find)
	return true
}
