package winrt

import (
	"errors"
	"testing"
)

// TestErrorForClassifiesCodes covers the mapping of result codes to the
// sentinel errors.
func TestErrorForClassifiesCodes(t *testing.T) {
	tests := []struct {
		name   string
		code   HResult
		target error
	}{
		{name: "success", code: HResultOK},
		{name: "false", code: HResultFalse},
		{name: "no interface", code: HResultNoInterface, target: ErrNoInterface},
		{name: "access denied", code: HResultAccessDenied, target: ErrAccessDenied},
		{name: "not found", code: HResultNotFound, target: ErrNotFound},
		{name: "changed mode", code: HResultChangedMode, target: ErrApartment},
		{name: "class", code: HResultClassNotRegistered, target: ErrClassNotFound},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := errorFor(test.code)
			if test.target == nil {
				if err != nil {
					t.Fatalf("errorFor(%#08x) = %v, want nil", uint32(test.code), err)
				}
				return
			}
			if !errors.Is(err, test.target) {
				t.Fatalf("errorFor(%#08x) = %v, want %v", uint32(test.code), err, test.target)
			}
		})
	}
}

// TestErrorForKeepsUnknownCode covers a failure that has no sentinel.
func TestErrorForKeepsUnknownCode(t *testing.T) {
	const code HResult = 0x8000FFFF
	err := errorFor(code)
	if err == nil {
		t.Fatal("errorFor returned nil")
	}
	if !errors.Is(err, code) {
		t.Fatalf("errorFor does not unwrap to the code: %v", err)
	}
	if !code.Failed() {
		t.Fatal("the test code is not a failure")
	}
	if HResultOK.Failed() || HResultFalse.Failed() {
		t.Fatal("a success code is reported as a failure")
	}
}
