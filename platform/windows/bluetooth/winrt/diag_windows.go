//go:build windows

//nolint:gosec // The diagnostic reads vtable entries and passes out-pointers to COM calls.
package winrt

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// Emit receives one diagnostic line as soon as the step that produced it
// finished. A fault in a later step therefore leaves the record of every
// earlier step, which is the whole point of this file.
type Emit func(line string)

// InspectProbe is one interface that a diagnostic queries from a factory or
// from the interface that a method returned.
type InspectProbe struct {
	// Name labels the interface in the report.
	Name string
	// IID is the interface identifier to query.
	IID GUID
}

// InspectMethod is one method that a diagnostic calls without in-arguments.
type InspectMethod struct {
	// Name labels the call in the report.
	Name string
	// Slot is the vtable slot of the interface.
	Slot uint16
	// Text reports a method that returns a WinRT string. The report prints the
	// length only, because a selector can carry device data.
	Text bool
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
	// ProbeCompletion registers and removes a completion handler on the result
	// of Method, which tests the delegate path on its own.
	ProbeCompletion bool
	// ExpectedDelegate is the identifier that the caller computed for the
	// delegate of Method, or nil. The probe reports whether the identifier
	// that Windows asked for matches it.
	ExpectedDelegate *GUID
	// Stall is called when one ABI step does not return within the stall
	// limit. It receives the step label and the slot. The caller writes the
	// evidence and ends the process, because the call cannot be interrupted.
	Stall func(label string, slot int)
}

// StallLimit is how long one ABI step may take before the diagnostic reports a
// stall. A BLE call that needs longer than this is broken, not slow.
const StallLimit = 10 * time.Second

// iidIAsyncInfo is IAsyncInfo. The diagnostic queries it before it reads a
// slot of an operation, because the query is the only safe way to know that
// the pointer is an asynchronous operation.
var iidIAsyncInfo = GUID{0x00000036, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}

// Apartment returns the apartment the runtime entered and the result code of
// its RoInitialize call.
func (r *Runtime) Apartment() (string, HResult) {
	return "multithreaded", r.initCode
}

// Inspect walks the ABI steps of one activation, emitting one line per step and
// returning the first step that returned a failing HRESULT, or "none".
//
// Every call is checked first: a pointer that is zero or misaligned, a vtable
// that is not readable, or a slot entry that is zero or -1 stops that branch
// with a SKIP line instead of jumping into unknown code.
func (r *Runtime) Inspect(req InspectRequest, emit Emit) string {
	in := &inspector{emit: emit, rt: r, stall: req.Stall, expected: req.ExpectedDelegate}
	if in.emit == nil {
		in.emit = func(string) {}
	}

	in.add("activation class=%q statics=%s", req.Class, req.Statics.String())
	if err := r.Do(func() error {
		units, err := encodeText(req.Class)
		if err != nil {
			in.add("WindowsCreateString class error=%v", err)
			return nil
		}
		handle, code := createStringHandle(units)
		in.add("WindowsCreateString class=%q units=%d hr=0x%08x handle=%s",
			req.Class, len(units), uint32(code), address(handle))
		if in.fail("WindowsCreateString", code) || handle == 0 {
			return nil
		}
		defer func() { _, _, _ = procWindowsDeleteString.Call(handle) }()

		factory, code := activationFactoryHandle(HString{handle: handle}, req.Statics)
		in.add("RoGetActivationFactory statics=%s hr=0x%08x factory=%s",
			req.Statics.String(), uint32(code), address(factory))
		if in.fail("RoGetActivationFactory", code) || factory == 0 {
			return nil
		}
		defer in.release("factory", factory)

		in.add("factory vtable %s", vtableText(factory, 16))
		in.queryAll("factory", factory, req.Probes)

		if req.Method == 0 {
			return nil
		}
		var operation uintptr
		code, ok := in.call("factory", factory, req.Method, unsafe.Pointer(&operation))
		in.add("%s slot=%d hr=0x%08x operation=%s",
			req.MethodName, req.Method, uint32(code), address(operation))
		if !ok {
			return nil
		}
		if in.fail(req.MethodName, code) || operation == 0 {
			in.control(factory, req.Control)
			return nil
		}
		defer in.release("operation", operation)
		in.add("operation vtable %s", vtableText(operation, 16))
		info, ok := in.asyncInfo(operation)
		if !ok {
			in.add("SKIP async calls on operation: the pointer does not implement IAsyncInfo")
			return nil
		}
		defer in.release("asyncinfo", info)
		if req.ProbeCompletion {
			in.probeCompletion(operation)
		}

		adapter, ok := in.inspectAsync(operation, info)
		if !ok || adapter == 0 {
			return nil
		}
		defer in.release("adapter", adapter)
		in.add("adapter vtable %s", vtableText(adapter, 16))
		in.queryAll("adapter", adapter, req.ResultProbes)
		return nil
	}); err != nil {
		// A panic inside the runtime call is recovered there and must still
		// leave a reason in the report.
		in.add("inspection aborted: %s", err.Error())
		if in.first == "none" {
			in.first = "inspection: " + err.Error()
		}
	}

	if in.first == "" {
		return "none"
	}
	return in.first
}

// inspector emits the lines of one diagnostic and remembers the first failure.
type inspector struct {
	emit     Emit
	rt       *Runtime
	stall    func(label string, slot int)
	expected *GUID
	first    string

	mu    sync.Mutex
	timer *time.Timer
}

// add emits one line.
func (in *inspector) add(format string, args ...any) {
	in.emit(fmt.Sprintf(format, args...))
}

// arm starts the stall watchdog of one ABI step.
func (in *inspector) arm(label string, slot uint16) {
	if in.stall == nil {
		return
	}
	in.mu.Lock()
	if in.timer != nil {
		in.timer.Stop()
	}
	in.timer = time.AfterFunc(StallLimit, func() { in.stall(label, int(slot)) })
	in.mu.Unlock()
}

// disarm stops the stall watchdog after the step returned.
func (in *inspector) disarm() {
	in.mu.Lock()
	if in.timer != nil {
		in.timer.Stop()
		in.timer = nil
	}
	in.mu.Unlock()
}

// callStep invokes one method with no in-arguments and one out-pointer under
// the stall watchdog.
func (in *inspector) callStep(label string, ptr uintptr, slot uint16, out unsafe.Pointer) HResult {
	// The line comes first, because a call that faults the process cannot
	// report anything afterwards.
	in.add("call %s slot=%d begin on %s", label, slot, address(ptr))
	in.arm(label, slot)
	args := make([]uintptr, 0, 1)
	if out != nil {
		args = append(args, uintptr(out))
	}
	code := interfaceCall(ptr, slot, args)
	in.disarm()
	runtime.KeepAlive(out)
	in.add("call %s slot=%d hr=0x%08x", label, slot, uint32(code))
	return code
}

// callInStep invokes one method with one in-argument under the stall watchdog.
// The argument is passed by value, which is how a delegate registration receives
// its handler, unlike an out-parameter that travels as an address.
func (in *inspector) callInStep(label string, ptr uintptr, slot uint16, arg uintptr) HResult {
	in.add("call %s slot=%d begin on %s", label, slot, address(ptr))
	in.arm(label, slot)
	code := interfaceCall(ptr, slot, []uintptr{arg})
	in.disarm()
	in.add("call %s slot=%d hr=0x%08x", label, slot, uint32(code))
	return code
}

// fail remembers the first failing step and reports whether the code failed.
func (in *inspector) fail(step string, code HResult) bool {
	if !code.Failed() {
		return false
	}
	if in.first == "" {
		in.first = fmt.Sprintf("%s hr=0x%08x", step, uint32(code))
	}
	return true
}

// callable checks that one vtable slot of a pointer can be called.
func (in *inspector) callable(label string, ptr uintptr, slot uint16) bool {
	// maxSlot bounds a slot to a plausible interface width, so a wrong pointer
	// cannot walk far past a vtable.
	const maxSlot = 64
	switch {
	case ptr == 0:
		in.add("SKIP slot %d on %s: pointer is zero", slot, label)
		return false
	case ptr%unsafe.Alignof(uintptr(0)) != 0:
		in.add("SKIP slot %d on %s: pointer %s is not 8-byte aligned", slot, label, address(ptr))
		return false
	case slot > maxSlot:
		in.add("SKIP slot %d on %s: slot is above %d", slot, label, maxSlot)
		return false
	}
	vtable := *(*uintptr)(pointerOf(ptr))
	if vtable == 0 || vtable%unsafe.Alignof(uintptr(0)) != 0 {
		in.add("SKIP slot %d on %s: vtable %s is not callable", slot, label, address(vtable))
		return false
	}
	entry := *(*uintptr)(pointerOf(vtable + uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	if entry == 0 || entry == ^uintptr(0) {
		in.add("SKIP slot %d on %s: entry %s is not callable", slot, label, address(entry))
		return false
	}
	return true
}

// call invokes one method with no in-arguments and one out-pointer.
func (in *inspector) call(label string, ptr uintptr, slot uint16, out unsafe.Pointer) (HResult, bool) {
	if !in.callable(label, ptr, slot) {
		return HResultFail, false
	}
	return in.callStep(label, ptr, slot, out), true
}

// release drops one reference after checking that the slot can be called.
func (in *inspector) release(label string, ptr uintptr) {
	if ptr == 0 {
		return
	}
	if !in.callable(label, ptr, slotRelease) {
		return
	}
	_ = in.callStep("release:"+label, ptr, slotRelease, nil)
}

// queryAll queries every interface of the list and releases each one.
func (in *inspector) queryAll(label string, target uintptr, probes []InspectProbe) {
	for _, probe := range probes {
		if !in.callable(label+" QueryInterface", target, slotQueryInterface) {
			return
		}
		var result uintptr
		iid := probe.IID
		in.arm(label+" QueryInterface "+probe.Name, slotQueryInterface)
		code := interfaceCall(target, slotQueryInterface, []uintptr{
			uintptr(unsafe.Pointer(&iid)),
			uintptr(unsafe.Pointer(&result)),
		})
		in.disarm()
		runtime.KeepAlive(&iid)
		in.add("%s QueryInterface %s iid=%s hr=0x%08x ptr=%s",
			label, probe.Name, probe.IID.String(), uint32(code), address(result))
		in.fail(label+" QueryInterface "+probe.Name, code)
		if code == 0 && result != 0 {
			in.release("qi:"+probe.Name, result)
		}
	}
}

// control calls one further method of the factory, which separates a broken
// slot from a failing service.
func (in *inspector) control(factory uintptr, method *InspectMethod) {
	if method == nil {
		return
	}
	if method.Text {
		var text HString
		code, ok := in.call("factory", factory, method.Slot, text.slot())
		if !ok {
			return
		}
		units := 0
		if code == 0 {
			units = len([]rune(text.String()))
			text.Close()
		}
		in.add("control %s slot=%d hr=0x%08x text_units=%d",
			method.Name, method.Slot, uint32(code), units)
		in.fail("control "+method.Name, code)
		return
	}
	var value uintptr
	code, ok := in.call("factory", factory, method.Slot, unsafe.Pointer(&value))
	if !ok {
		return
	}
	in.add("control %s slot=%d hr=0x%08x value=%s",
		method.Name, method.Slot, uint32(code), address(value))
	in.fail("control "+method.Name, code)
	if code == 0 && value != 0 {
		in.release("control:"+method.Name, value)
	}
}

// asyncInfo returns the IAsyncInfo view of the operation, which is the only
// safe pointer for the status, error, cancel and close methods. The caller
// releases the returned pointer.
func (in *inspector) asyncInfo(operation uintptr) (uintptr, bool) {
	if !in.callable("operation", operation, slotQueryInterface) {
		return 0, false
	}
	var result uintptr
	iid := iidIAsyncInfo
	in.arm("operation QueryInterface IAsyncInfo", slotQueryInterface)
	code := interfaceCall(operation, slotQueryInterface, []uintptr{
		uintptr(unsafe.Pointer(&iid)),
		uintptr(unsafe.Pointer(&result)),
	})
	in.disarm()
	runtime.KeepAlive(&iid)
	in.add("operation QueryInterface IAsyncInfo iid=%s hr=0x%08x ptr=%s",
		iid.String(), uint32(code), address(result))
	if code != 0 || result == 0 {
		in.fail("operation QueryInterface IAsyncInfo", code)
		return 0, false
	}
	return result, true
}

// probeCompletion registers and removes a completion handler on the operation,
// which tests the delegate path separately from the status path.
// It runs on the apartment thread, inside the same runtime call as the rest of
// the inspection: a nested Runtime.Do here would wait for a loop that this
// goroutine is running, which is a deadlock.
func (in *inspector) probeCompletion(operation uintptr) {
	state := newAsyncState()
	handle := in.rt.callbacks.newCompleted(in.rt, state, in.rt.Generation())
	in.rt.ResetCallbackQueries()
	put := in.callInStep("probe:put_Completed", operation, slotAsyncPutCompleted, handle.ptr)
	in.add("probe put_Completed handler=%s hr=0x%08x", address(handle.ptr), uint32(put))
	in.printQueries("probe")
	if in.expected != nil {
		in.add("probe delegate matches the computed iid=%v", in.askedIID(*in.expected))
	}
	if put.Failed() {
		// A failed registration left no handler behind, and some operations
		// fault in get_Completed after it, so the probe stops here.
		in.add("probe get_Completed skipped: put_Completed failed")
		in.rt.callbacks.drop(handle)
		in.fail("put_Completed", put)
		return
	}
	var current uintptr
	get := in.callStep("probe:get_Completed", operation, slotAsyncGetCompleted, unsafe.Pointer(&current))
	in.add("probe get_Completed hr=0x%08x handler=%s", uint32(get), address(current))
	if !get.Failed() && current != 0 {
		// get_Completed returns a reference on the handler, which the probe
		// owns until it releases it.
		in.release("probe:get_Completed", current)
	}
	remove := in.callInStep("probe:put_Completed null", operation, slotAsyncPutCompleted, 0)
	in.add("probe put_Completed null hr=0x%08x", uint32(remove))
	in.add("probe handler delivered before removal=%v", state.current() != AsyncStarted)
	in.rt.callbacks.drop(handle)
	in.fail("put_Completed", put)
	in.fail("probe:get_Completed", get)
}

// printQueries emits the QueryInterface answers that the last step produced.
func (in *inspector) printQueries(label string) {
	for _, answer := range in.rt.CallbackQueries() {
		result := "no"
		if answer.OK {
			result = "ok"
		}
		in.add("%s callback QI %s -> %s", label, answer.IID.String(), result)
	}
}

// askedIID reports whether one identifier was requested and answered.
func (in *inspector) askedIID(want GUID) bool {
	for _, answer := range in.rt.CallbackQueries() {
		if answer.IID == want && answer.OK {
			return true
		}
	}
	return false
}

// inspectAsync reports the state of an operation for up to 30 seconds, with a
// status line every 500 ms, then reads the result when the operation finished.
// The status methods are called on the IAsyncInfo view and GetResults on the
// operation view.
func (in *inspector) inspectAsync(operation, info uintptr) (uintptr, bool) {
	const (
		waitLimit = 30 * time.Second
		waitStep  = 500 * time.Millisecond
	)
	var status int32
	for waited := time.Duration(0); ; waited += waitStep {
		var read int32
		code, ok := in.call("asyncinfo", info, slotAsyncStatus, unsafe.Pointer(&read))
		if !ok {
			return 0, false
		}
		if in.fail("IAsyncInfo get_Status", code) {
			return 0, false
		}
		status = read
		in.add("wait %s get_Status hr=0x%08x status=%d (%s)",
			waited, uint32(code), status, asyncStatusName(status))
		if status != 0 || waited >= waitLimit {
			break
		}
		time.Sleep(waitStep)
	}

	var id uint32
	code, ok := in.call("asyncinfo", info, slotAsyncID, unsafe.Pointer(&id))
	if !ok {
		return 0, false
	}
	in.add("IAsyncInfo get_Id hr=0x%08x id=%d", uint32(code), id)
	if in.fail("IAsyncInfo get_Id", code) {
		return 0, false
	}

	var asyncErr int32
	code, ok = in.call("asyncinfo", info, slotAsyncErrorCode, unsafe.Pointer(&asyncErr))
	if !ok {
		return 0, false
	}
	in.add("IAsyncInfo get_ErrorCode hr=0x%08x errorcode=0x%08x", uint32(code), uint32(asyncErr))
	if in.fail("IAsyncInfo get_ErrorCode", code) {
		return 0, false
	}
	if status == 3 {
		in.add("operation failed with errorcode=0x%08x", uint32(asyncErr))
	}

	if status != 1 {
		in.add("adapter pointer none: GetResults not called, status=%s", asyncStatusName(status))
		if in.first == "" {
			in.first = "IAsyncInfo get_Status: " + asyncStatusName(status) + " after 30s"
		}
		return 0, false
	}

	var adapter uintptr
	code, ok = in.call("operation", operation, slotAsyncGetResults, unsafe.Pointer(&adapter))
	if !ok {
		return 0, false
	}
	in.add("GetResults hr=0x%08x adapter=%s", uint32(code), address(adapter))
	if in.fail("GetResults", code) {
		return 0, false
	}
	return adapter, true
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

// address renders one pointer of this process.
func address(value uintptr) string {
	return fmt.Sprintf("0x%012x", value)
}
