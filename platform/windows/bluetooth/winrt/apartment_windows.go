//go:build windows

package winrt

// apartmentInitCode joins the multithreaded apartment and returns the raw
// result code of RoInitialize.
func apartmentInitCode() HResult {
	code, _, _ := procRoInitialize.Call(roInitMultithreaded)
	return HResult(uint32(code))
}

// apartmentUninit leaves the apartment of the current thread.
func apartmentUninit() {
	_, _, _ = procRoUninitialize.Call()
}
