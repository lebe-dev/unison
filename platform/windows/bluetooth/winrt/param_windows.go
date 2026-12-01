//go:build windows

//nolint:gosec // The WinRT ABI hands string pointers to syscall.SyscallN.
package winrt

import (
	"runtime"
	"unsafe"
)

// ParameterizedIID computes the identifier of one parameterized type instance,
// for example IAsyncOperationCompletedHandler<BluetoothAdapter>. The first name
// is the parameterized type, every other name is one type argument, both in the
// form that RoParseTypeName returns.
//
// The diagnostic uses it to check the identifier that Windows asks a delegate
// for. A parameterized identifier cannot be derived from an erased type, so the
// binding itself learns it from the first QueryInterface of a delegate.
func ParameterizedIID(names []string) (GUID, error) {
	if len(names) == 0 {
		return GUID{}, ErrNilCall
	}
	buffer := make([]uint16, 0, 128)
	offsets := make([]int, len(names))
	for index, name := range names {
		units, err := encodeText(name)
		if err != nil {
			return GUID{}, err
		}
		offsets[index] = len(buffer)
		buffer = append(buffer, units...)
		buffer = append(buffer, 0)
	}
	ptrs := make([]*uint16, len(names))
	for index := range names {
		ptrs[index] = &buffer[offsets[index]]
	}

	var iid GUID
	code, _, _ := procRoGetParameterizedTypeInstanceIID.Call(
		uintptr(len(names)),
		uintptr(unsafe.Pointer(&ptrs[0])),
		0,
		uintptr(unsafe.Pointer(&iid)),
		0,
	)
	runtime.KeepAlive(buffer)
	runtime.KeepAlive(ptrs)
	if err := errorFor(HResult(uint32(code))); err != nil {
		return GUID{}, err
	}
	return iid, nil
}
