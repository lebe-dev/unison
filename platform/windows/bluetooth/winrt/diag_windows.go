//go:build windows

//nolint:gosec // The diagnostic reads vtable entries and passes out-pointers to syscall-free COM calls.
package winrt

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"
	"unsafe"
)

// InspectProbe is one interface that a diagnostic queries from a factory or
// from the interface that a method returned.
type InspectProbe struct {
	// Name labels the interface in the report.
	Name string
	// IID is the interface identifier to query.
	IID GUID
}

// InspectRequest describes one activation diagnostic: the class to activate,
// the interface to fetch, the interfaces to query, one method to call and the
// interfaces to query from its result.
type InspectRequest struct {
	// Class is the runtime class name to activate.
	Class string
	// Statics is the interface requested from RoGetActivationFactory.
	Statics GUID
	// Probes are queried from the factory in order.
	Probes []InspectProbe
	// Method is a vtable slot of Statics. A zero slot skips the call.
	Method uint16
	// MethodName labels the method call in the report.
	MethodName string
	// ResultProbes are queried from the interface that the method returned.
	ResultProbes []InspectProbe
	// Control is one further method of Statics that the diagnostic calls when
	// the main method fails. It contrasts a working call with the failing one.
	Control *InspectMethod
}

// InspectMethod is one method that a diagnostic calls without arguments.
type InspectMethod struct {
	// Name labels the call in the report.
	Name string
	// Slot is the vtable slot of the interface.
	Slot uint16
	// Text reports a method that returns a WinRT string. The report prints its
	// length only, because a selector can carry device data.
	Text bool
}

// Apartment returns the apartment the runtime entered and the result code of
// its RoInitialize call.
func (r *Runtime) Apartment() (string, HResult) {
	return "multithreaded", r.initCode
}

// Inspect walks the ABI steps of one activation and returns one line per step.
// The last line names the first step that returned a failing HRESULT, so a
// paste of the block shows where a binding call breaks.
//
// The lines carry interface pointers and vtable entries, which are addresses of
// this process and not identifiers of a device. No device data is read.
func (r *Runtime) Inspect(req InspectRequest) []string {
	lines := make([]string, 0, 40)
	add := func(format string, args ...any) {
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	firstFailure := ""
	fail := func(step string, code HResult) bool {
		if code.Failed() {
			if firstFailure == "" {
				firstFailure = fmt.Sprintf("%s hr=0x%08x", step, uint32(code))
			}
			return true
		}
		return false
	}

	apartment, initCode := r.Apartment()
	add("apartment %s, RoInitialize hr=0x%08x", apartment, uint32(initCode))
	add("abi goos=%s goarch=%s", runtime.GOOS, runtime.GOARCH)

	_ = r.Do(func() error {
		units, err := encodeText(req.Class)
		if err != nil {
			add("WindowsCreateString class error=%v", err)
			return nil
		}
		handle, code := createStringHandle(units)
		add("WindowsCreateString class=%q units=%d hr=0x%08x handle=%s",
			req.Class, len(units), uint32(code), address(handle))
		if fail("WindowsCreateString", code) || handle == 0 {
			return nil
		}
		defer func() { _, _, _ = procWindowsDeleteString.Call(handle) }()

		factory, code := activationFactoryHandle(HString{handle: handle}, req.Statics)
		add("RoGetActivationFactory statics=%s hr=0x%08x factory=%s",
			req.Statics.String(), uint32(code), address(factory))
		if fail("RoGetActivationFactory", code) || factory == 0 {
			return nil
		}
		defer releaseInterface(factory)
		add("factory vtable %s", vtableText(factory, 16))
		queryProbes(factory, "factory", req.Probes, add, fail)

		if req.Method == 0 {
			return nil
		}
		var operation uintptr
		code = interfaceCall(factory, req.Method, []uintptr{uintptr(unsafe.Pointer(&operation))})
		add("%s slot=%d hr=0x%08x operation=%s",
			req.MethodName, req.Method, uint32(code), address(operation))
		if fail(req.MethodName, code) || operation == 0 {
			inspectControl(factory, req.Control, add, fail)
			return nil
		}
		defer releaseInterface(operation)
		add("operation vtable %s", vtableText(operation, 16))

		result, ok := inspectAsync(operation, add, fail)
		if !ok || result == 0 {
			return nil
		}
		defer releaseInterface(result)
		add("adapter vtable %s", vtableText(result, 16))
		queryProbes(result, "adapter", req.ResultProbes, add, fail)
		return nil
	})

	verdict := "none"
	if firstFailure != "" {
		verdict = firstFailure
	}
	return append(lines, "verdict first failure: "+verdict)
}

// inspectControl calls one further method of the factory, which separates a
// broken slot from a failing service.
func inspectControl(factory uintptr, method *InspectMethod, add func(string, ...any), fail func(string, HResult) bool) {
	if method == nil {
		return
	}
	if method.Text {
		var text HString
		code := interfaceCall(factory, method.Slot, []uintptr{uintptr(text.slot())})
		units := 0
		if code == 0 {
			units = len([]rune(text.String()))
			text.Close()
		}
		add("control %s slot=%d hr=0x%08x text_units=%d", method.Name, method.Slot, uint32(code), units)
		fail("control "+method.Name, code)
		return
	}
	var value uintptr
	code := interfaceCall(factory, method.Slot, []uintptr{uintptr(unsafe.Pointer(&value))})
	add("control %s slot=%d hr=0x%08x value=%s", method.Name, method.Slot, uint32(code), address(value))
	fail("control "+method.Name, code)
	if value != 0 {
		releaseInterface(value)
	}
}

// inspectAsync reports the IAsyncInfo state of an operation and waits a short
// while for a pending operation before it reads the result.
func inspectAsync(operation uintptr, add func(string, ...any), fail func(string, HResult) bool) (uintptr, bool) {
	status := int32(-1)
	for range 20 {
		var read int32
		code := interfaceCall(operation, 7, []uintptr{uintptr(unsafe.Pointer(&read))})
		if fail("IAsyncInfo get_Status", code) {
			return 0, false
		}
		status = read
		if status != 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	var id uint32
	code := interfaceCall(operation, 6, []uintptr{uintptr(unsafe.Pointer(&id))})
	add("IAsyncInfo get_Id hr=0x%08x id=%d", uint32(code), id)
	if fail("IAsyncInfo get_Id", code) {
		return 0, false
	}
	add("IAsyncInfo get_Status hr=0x00000000 status=%d (%s)", status, asyncStatusName(status))
	var asyncErr int32
	code = interfaceCall(operation, 8, []uintptr{uintptr(unsafe.Pointer(&asyncErr))})
	add("IAsyncInfo get_ErrorCode hr=0x%08x errorcode=0x%08x", uint32(code), uint32(asyncErr))
	if fail("IAsyncInfo get_ErrorCode", code) {
		return 0, false
	}

	var result uintptr
	code = interfaceCall(operation, 13, []uintptr{uintptr(unsafe.Pointer(&result))})
	add("GetResults hr=0x%08x result=%s", uint32(code), address(result))
	if fail("GetResults", code) {
		return 0, false
	}
	return result, true
}

// queryProbes queries every interface of the list and releases each one.
func queryProbes(
	target uintptr,
	label string,
	probes []InspectProbe,
	add func(string, ...any),
	fail func(string, HResult) bool,
) {
	for _, probe := range probes {
		queried, err := queryInterface(target, probe.IID)
		code := codeOfError(err)
		add("%s QueryInterface %s iid=%s hr=0x%08x ptr=%s",
			label, probe.Name, probe.IID.String(), uint32(code), address(queried))
		fail(label+" QueryInterface "+probe.Name, code)
		if queried != 0 {
			releaseInterface(queried)
		}
	}
}

// codeOfError returns the result code that a failed call carried.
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

// vtableText renders the first entries of one vtable as method pointers.
func vtableText(ptr uintptr, count int) string {
	if ptr == 0 {
		return "none"
	}
	vtable := *(*uintptr)(pointerOf(ptr))
	entries := make([]string, 0, count)
	for index := range count {
		entry := *(*uintptr)(pointerOf(vtable + uintptr(index)*unsafe.Sizeof(uintptr(0))))
		entries = append(entries, address(entry))
	}
	return strings.Join(entries, " ")
}

// asyncStatusName names the state of an asynchronous operation.
func asyncStatusName(status int32) string {
	switch status {
	case 0:
		return "started"
	case 1:
		return "completed"
	case 2:
		return "canceled"
	case 3:
		return "error"
	}
	return "unknown"
}

// address renders one pointer of this process.
func address(value uintptr) string {
	return fmt.Sprintf("0x%012x", value)
}
