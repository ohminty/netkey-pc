package daemon

import (
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32     = windows.NewLazySystemDLL("kernel32.dll")
	powerCreate  = kernel32.NewProc("PowerCreateRequest")
	powerSet     = kernel32.NewProc("PowerSetRequest")
	powerClear   = kernel32.NewProc("PowerClearRequest")
	powerMu      sync.Mutex
	powerHandle  uintptr
	powerReason  *uint16
	powerContext reasonContext
)

// reasonContext is REASON_CONTEXT with a simple reason string (the union is 24 bytes on 64-bit Windows).
type reasonContext struct {
	Version uint32
	Flags   uint32
	Reason  *uint16
	_       [16]byte
}

const (
	powerRequestContextSimpleString = 0x1
	powerRequestSystemRequired      = 1
)

// keepAwake holds or drops a "system required" power request: idle sleep doesn't end a party this PC hosts. It
// can't stop a closed lid, Sleep from the Start menu or an update restart (the party resumes after those).
func keepAwake(on bool) {
	powerMu.Lock()
	defer powerMu.Unlock()
	if powerHandle == 0 {
		if !on {
			return
		}
		powerReason, _ = windows.UTF16PtrFromString("Hosting a NetKey party")
		powerContext = reasonContext{Flags: powerRequestContextSimpleString, Reason: powerReason}
		h, _, _ := powerCreate.Call(uintptr(unsafe.Pointer(&powerContext)))
		if h == 0 || h == uintptr(windows.InvalidHandle) {
			return
		}
		powerHandle = h
	}
	if on {
		powerSet.Call(powerHandle, powerRequestSystemRequired)
	} else {
		powerClear.Call(powerHandle, powerRequestSystemRequired)
	}
}
