//go:build windows

//nolint:gosec // The WinRT ABI passes interface and string pointers to syscall.SyscallN.
package winrt

import (
	"golang.org/x/sys/windows"
)

// combase exports the WinRT activation and string functions.
var combase = windows.NewLazySystemDLL("combase.dll")

var (
	procRoInitialize                      = combase.NewProc("RoInitialize")
	procRoUninitialize                    = combase.NewProc("RoUninitialize")
	procRoGetActivationFactory            = combase.NewProc("RoGetActivationFactory")
	procRoActivateInstance                = combase.NewProc("RoActivateInstance")
	procWindowsCreateString               = combase.NewProc("WindowsCreateString")
	procWindowsDeleteString               = combase.NewProc("WindowsDeleteString")
	procWindowsGetStringRawBuffer         = combase.NewProc("WindowsGetStringRawBuffer")
	procRoGetParameterizedTypeInstanceIID = combase.NewProc("RoGetParameterizedTypeInstanceIID")
)

// Apartment types of RoInitialize.
const (
	// roInitMultithreaded is RO_INIT_MULTITHREADED.
	roInitMultithreaded = 1
)
