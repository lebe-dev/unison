//go:build !windows

package winrt

// ParameterizedIID reports that the platform has no WinRT type system.
func ParameterizedIID([]string) (GUID, error) { return GUID{}, ErrUnsupported }
