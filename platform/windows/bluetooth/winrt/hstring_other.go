//go:build !windows

//nolint:gosec // The stub exposes the out-parameter slot of the string.
package winrt

import "unsafe"

// HString keeps a copy of the text. The stub preserves the conversion rules so
// the binding layer and its tests build and run off Windows; it cannot prove
// the behaviour of WindowsCreateString, which the Windows smoke test covers.
type HString struct {
	text string
}

// newHString validates the text and keeps a copy.
func newHString(text string) (HString, error) {
	if _, err := encodeText(text); err != nil {
		return HString{}, err
	}
	return HString{text: text}, nil
}

// slot returns the memory a method would write the handle into.
func (h *HString) slot() unsafe.Pointer {
	return unsafe.Pointer(&h.text)
}

// String returns the text of the string.
func (h HString) String() string { return h.text }

// Close drops no copy, because the stub holds the text in Go memory.
func (h HString) Close() {}

// valid reports whether the string holds text or was created empty.
func (h HString) valid() bool { return true }
