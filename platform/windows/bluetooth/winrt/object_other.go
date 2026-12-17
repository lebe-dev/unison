//go:build !windows

package winrt

// The stub keeps the runtime, the apartment thread and the bookkeeping of the
// package usable off Windows, so the transport tests compile and run. Every
// call that would reach COM reports ErrUnsupported.

// apartmentInitCode reports the success of a platform without an apartment.
func apartmentInitCode() HResult { return 0 }

// apartmentUninit leaves no apartment.
func apartmentUninit() {}

// queryInterface reports ErrUnsupported.
func queryInterface(_ uintptr, _ GUID) (uintptr, error) { return 0, ErrUnsupported }

// releaseInterface has nothing to release.
func releaseInterface(_ uintptr) {}

// addRefInterface has nothing to keep alive.
func addRefInterface(_ uintptr) {}

// activationFactory reports ErrUnsupported.
func activationFactory(_ string, _ GUID) (uintptr, error) { return 0, ErrUnsupported }

// activateInstance reports ErrUnsupported.
func activateInstance(_ string) (uintptr, error) { return 0, ErrUnsupported }

// callInterface reports ErrUnsupported.
func callInterface(_ *Runtime, _ uintptr, _ uint16, _ Out, _ []Arg) error {
	return ErrUnsupported
}
