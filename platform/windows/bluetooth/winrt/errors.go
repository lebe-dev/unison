package winrt

import (
	"errors"
	"fmt"
)

// Errors of the runtime and of the binding layer. A failure that carries a
// result code also unwraps to that code, so a caller can compare the exact
// HResult without reading the message.
var (
	// ErrUnsupported reports a call that the current platform cannot serve.
	ErrUnsupported = errors.New("winrt: unsupported on this platform")
	// ErrClosed reports a call on a runtime that has been closed.
	ErrClosed = errors.New("winrt: runtime is closed")
	// ErrReleased reports a call on an interface that has been released.
	ErrReleased = errors.New("winrt: interface is released")
	// ErrBorrowed reports an attempt to release an interface that the
	// callback or the call did not hand over.
	ErrBorrowed = errors.New("winrt: borrowed interface cannot be released")
	// ErrCallbackCall reports a runtime call from an event callback.
	ErrCallbackCall = errors.New("winrt: event callbacks cannot call the runtime")
	// ErrCanceled reports an asynchronous operation that the system canceled.
	ErrCanceled = errors.New("winrt: operation was canceled")
	// ErrFailed reports an asynchronous operation that failed. The result
	// code follows it.
	ErrFailed = errors.New("winrt: operation failed")
	// ErrClassNotFound reports a runtime class that is not registered.
	ErrClassNotFound = errors.New("winrt: runtime class is not registered")
	// ErrNoInterface reports a requested interface that the object does not
	// implement.
	ErrNoInterface = errors.New("winrt: interface is not implemented")
	// ErrAccessDenied reports a missing permission for a runtime class.
	ErrAccessDenied = errors.New("winrt: access denied")
	// ErrNotFound reports a missing object or value.
	ErrNotFound = errors.New("winrt: not found")
	// ErrApartment reports a thread that already belongs to another
	// apartment.
	ErrApartment = errors.New("winrt: thread already has another apartment")
	// ErrEmptyClass reports an empty runtime class name.
	ErrEmptyClass = errors.New("winrt: empty runtime class name")
	// ErrNilCall reports a nil function handed to the runtime.
	ErrNilCall = errors.New("winrt: nil runtime call")
	// ErrNilSink reports a nil event sink.
	ErrNilSink = errors.New("winrt: nil event sink")
)

// HResult is a COM or WinRT result code.
type HResult uint32

// Result codes that the package classifies into the errors above.
const (
	HResultOK                 HResult = 0x00000000
	HResultFalse              HResult = 0x00000001
	HResultNoInterface        HResult = 0x80004002
	HResultAbort              HResult = 0x80004004
	HResultFail               HResult = 0x80004005
	HResultInvalidArg         HResult = 0x80070057
	HResultAccessDenied       HResult = 0x80070005
	HResultNotFound           HResult = 0x80070490
	HResultTimeout            HResult = 0x800705B4
	HResultChangedMode        HResult = 0x80010106
	HResultClassNotRegistered HResult = 0x80040154
)

// Error returns the result code in hexadecimal form.
func (h HResult) Error() string {
	return fmt.Sprintf("winrt: hresult %#08x", uint32(h))
}

// Failed reports whether the code is a failure code.
func (h HResult) Failed() bool { return h&0x80000000 != 0 }

// hresultError is a failure that the package does not classify further.
type hresultError struct {
	code HResult
}

func (e hresultError) Error() string { return e.code.Error() }

func (e hresultError) Unwrap() error { return e.code }

// classified maps the result codes with a sentinel error.
var classified = map[HResult]error{
	HResultNoInterface:        ErrNoInterface,
	HResultAccessDenied:       ErrAccessDenied,
	HResultNotFound:           ErrNotFound,
	HResultChangedMode:        ErrApartment,
	HResultClassNotRegistered: ErrClassNotFound,
}

// codeOfError returns the result code that a failed call carried. A nil error
// reports success.
func codeOfError(err error) HResult {
	if err == nil {
		return 0
	}
	var code HResult
	if errors.As(err, &code) {
		return code
	}
	return HResultFail
}

// errorFor converts a result code to an error. Success codes, including
// S_FALSE, yield a nil error.
func errorFor(code HResult) error {
	if !code.Failed() {
		return nil
	}
	if err, ok := classified[code]; ok {
		return err
	}
	return hresultError{code: code}
}
