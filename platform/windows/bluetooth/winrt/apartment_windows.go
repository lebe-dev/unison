//go:build windows

package winrt

// apartmentInit joins the multithreaded apartment of the current thread.
func apartmentInit() error {
	code, _, _ := procRoInitialize.Call(roInitMultithreaded)
	return errorFor(HResult(uint32(code)))
}

// apartmentUninit leaves the apartment of the current thread.
func apartmentUninit() {
	_, _, _ = procRoUninitialize.Call()
}
