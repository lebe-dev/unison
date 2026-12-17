//go:build windows

//nolint:gosec // The WinRT ABI hands addresses to and from syscall.SyscallN.
package winrt

import "unsafe"

// pointerOf rebuilds a pointer from an address that the OS returned or from an
// address that was passed to it. The value never points into the Go stack, so
// it stays valid while the call that produced it runs.
func pointerOf(address uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&address))
}
