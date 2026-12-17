//go:build windows

//nolint:gosec // The WinRT ABI passes string pointers to syscall.SyscallN.
package winrt

import (
	"runtime"
	"unsafe"
)

// HString is one reference to a WinRT string.
type HString struct {
	handle uintptr
}

// newHString creates a WinRT string.
func newHString(text string) (HString, error) {
	units, err := encodeText(text)
	if err != nil {
		return HString{}, err
	}
	handle, code := createStringHandle(units)
	if err := errorFor(code); err != nil {
		return HString{}, err
	}
	return HString{handle: handle}, nil
}

// createStringHandle creates one WinRT string from UTF-16 units and returns the
// raw result code of WindowsCreateString.
func createStringHandle(units []uint16) (uintptr, HResult) {
	var source *uint16
	if len(units) > 0 {
		source = &units[0]
	}
	var handle uintptr
	code, _, _ := procWindowsCreateString.Call(
		uintptr(unsafe.Pointer(source)),
		uintptr(len(units)),
		uintptr(unsafe.Pointer(&handle)),
	)
	runtime.KeepAlive(units)
	return handle, HResult(uint32(code))
}

// slot returns the memory a method writes the handle into.
func (h *HString) slot() unsafe.Pointer {
	return unsafe.Pointer(&h.handle)
}

// String returns the text of the string.
func (h HString) String() string {
	if h.handle == 0 {
		return ""
	}
	var length uint32
	buffer, _, _ := procWindowsGetStringRawBuffer.Call(
		h.handle,
		uintptr(unsafe.Pointer(&length)),
	)
	if buffer == 0 || length == 0 {
		return ""
	}
	units := unsafe.Slice((*uint16)(pointerOf(buffer)), length)
	return decodeText(units)
}

// Close drops the reference of the string.
func (h HString) Close() {
	if h.handle == 0 {
		return
	}
	_, _, _ = procWindowsDeleteString.Call(h.handle)
}

// valid reports whether the string holds a handle.
func (h HString) valid() bool { return h.handle != 0 }
