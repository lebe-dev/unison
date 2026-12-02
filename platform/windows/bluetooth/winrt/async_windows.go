//go:build windows

//nolint:gosec // The WinRT ABI passes interface pointers to syscall.SyscallN.
package winrt

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// Vtable slots of IAsyncInfo and of the operation interface that follows it.
const (
	slotAsyncStatus       = 7
	slotAsyncErrorCode    = 8
	slotAsyncCancel       = 9
	slotAsyncPutCompleted = 11
	slotAsyncGetCompleted = 12
	slotAsyncGetResults   = 13
)

// AsyncOperation is one IAsyncOperation<T> or IAsyncAction of a runtime.
type AsyncOperation struct {
	rt    *Runtime
	obj   Object
	state *asyncState

	used       atomic.Bool
	mu         sync.Mutex
	cb         callbackHandle
	registered bool
}

// awaitTimeout bounds an await whose context carries no deadline of its own.
const awaitTimeout = 30 * time.Second

// newOperation wraps the interface as an asynchronous operation.
func newOperation(object Object) *AsyncOperation {
	return &AsyncOperation{rt: object.ref.rt, obj: object, state: newAsyncState()}
}

// Await waits for the operation and stores its result.
func (o *AsyncOperation) Await(ctx context.Context, out Out) error {
	if o == nil || o.rt == nil {
		return ErrReleased
	}
	if o.used.Swap(true) {
		return ErrReleased
	}
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, awaitTimeout)
		defer cancel()
	}
	if err := o.register(); err != nil {
		_ = o.Release()
		return err
	}

	waited := time.Now()
	_, waitErr := o.state.wait(ctx, o.rt.stopped)
	o.rt.tracef("await: wait ended after %s (err=%v)",
		time.Since(waited).Round(time.Millisecond), waitErr)
	finishErr := o.finish(waitErr != nil, out)
	releaseErr := o.Release()

	switch {
	case waitErr != nil:
		return waitErr
	case finishErr != nil:
		return finishErr
	default:
		return releaseErr
	}
}

// register subscribes the completion handler on the apartment thread.
func (o *AsyncOperation) register() error {
	return o.rt.Do(func() error {
		ptr := o.obj.ptr()
		if ptr == 0 {
			return ErrReleased
		}
		o.rt.tracef("await: get_Status begin")
		status, err := readAsyncStatus(ptr)
		if err != nil {
			o.rt.tracef("await: get_Status hr=0x%08x failed", uint32(codeOfError(err)))
			return err
		}
		o.rt.tracef("await: get_Status hr=0x00000000 status=%d (%s)", status, status)
		if status != AsyncStarted {
			// The operation finished before the handler was registered.
			o.state.complete(status)
			return nil
		}
		handle := o.rt.callbacks.newCompleted(o.rt, o.state, o.rt.Generation())
		o.rt.tracef("await: put_Completed handler=0x%012x begin", handle.ptr)
		code := putCompletedCode(ptr, handle)
		o.rt.tracef("await: put_Completed handler=0x%012x hr=0x%08x", handle.ptr, uint32(code))
		if err := errorFor(code); err != nil {
			o.rt.callbacks.drop(handle)
			return err
		}
		o.mu.Lock()
		o.cb = handle
		o.registered = true
		o.mu.Unlock()
		return nil
	})
}

// finish removes the handler, reports the outcome and reads the result. An
// abandoned wait cancels the operation instead of waiting for it.
func (o *AsyncOperation) finish(abandoned bool, out Out) error {
	return o.rt.Do(func() error {
		ptr := o.obj.ptr()
		if ptr == 0 {
			return ErrReleased
		}
		if err := o.detach(); err != nil {
			return err
		}
		if abandoned {
			_ = cancelAsync(ptr)
		}

		o.rt.tracef("finish: get_Status begin")
		status, err := readAsyncStatus(ptr)
		if err != nil {
			o.rt.tracef("finish: get_Status hr=0x%08x failed", uint32(codeOfError(err)))
			return err
		}
		o.rt.tracef("finish: get_Status hr=0x00000000 status=%d (%s)", status, status)
		if !abandoned {
			o.state.complete(status)
		}
		switch status {
		case AsyncError:
			o.rt.tracef("finish: get_ErrorCode begin")
			code, err := readAsyncError(ptr)
			if err != nil {
				o.rt.tracef("finish: get_ErrorCode hr=0x%08x failed", uint32(codeOfError(err)))
				return err
			}
			o.rt.tracef("finish: get_ErrorCode hr=0x00000000 errorcode=0x%08x", uint32(code))
			return fmt.Errorf("%w: %w", ErrFailed, code)
		case AsyncCanceled:
			return ErrCanceled
		case AsyncCompleted:
			if out == nil {
				return nil
			}
			o.rt.tracef("finish: GetResults begin")
			err := callInterface(o.rt, ptr, slotAsyncGetResults, out, nil)
			o.rt.tracef("finish: GetResults hr=0x%08x", uint32(codeOfError(err)))
			return err
		case AsyncStarted:
			return nil
		}
		return nil
	})
}

// Release drops the completion handler and the operation.
func (o *AsyncOperation) Release() error {
	if o == nil {
		return ErrReleased
	}
	o.rt.forgetOperation(o)

	var first error
	if !o.rt.Closed() {
		if err := o.rt.Do(o.detach); err != nil && !errors.Is(err, ErrReleased) && !errors.Is(err, ErrClosed) {
			first = err
		}
	}
	if err := o.obj.Release(); err != nil && !errors.Is(err, ErrReleased) && !errors.Is(err, ErrClosed) && first == nil {
		first = err
	}
	o.state.close()
	return first
}

// detach removes the completion handler on the apartment thread.
func (o *AsyncOperation) detach() error {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	handle := o.cb
	registered := o.registered
	o.cb = callbackHandle{}
	o.registered = false
	o.mu.Unlock()
	if !registered {
		return nil
	}

	var first error
	// The Completed property of an operation holds one handler, so removing it
	// sets the property to null instead of using a registration token.
	o.rt.tracef("await: put_Completed null begin")
	code := putCompletedCode(o.obj.ptr(), callbackHandle{})
	o.rt.tracef("await: put_Completed null hr=0x%08x", uint32(code))
	if err := errorFor(code); err != nil {
		first = err
	}
	o.rt.callbacks.drop(handle)
	return first
}

// putCompletedCode sets the completion handler and returns the raw result. A
// zero handle removes the current handler, because the ABI stores the handler
// in a property instead of using an add and remove pair.
func putCompletedCode(ptr uintptr, handle callbackHandle) HResult {
	if ptr == 0 {
		return HResultInvalidArg
	}
	return interfaceCall(ptr, slotAsyncPutCompleted, []uintptr{handle.ptr})
}

// readAsyncStatus returns the state of the operation.
func readAsyncStatus(ptr uintptr) (AsyncStatus, error) {
	var status int32
	code := interfaceCall(ptr, slotAsyncStatus, []uintptr{uintptr(unsafe.Pointer(&status))})
	if err := errorFor(code); err != nil {
		return AsyncStarted, err
	}
	return AsyncStatus(uint32(status)), nil
}

// readAsyncError returns the failure code of an operation that failed.
func readAsyncError(ptr uintptr) (HResult, error) {
	var code int32
	hr := interfaceCall(ptr, slotAsyncErrorCode, []uintptr{uintptr(unsafe.Pointer(&code))})
	if err := errorFor(hr); err != nil {
		return HResultFail, err
	}
	return HResult(uint32(code)), nil
}

// cancelAsync asks the operation to stop.
func cancelAsync(ptr uintptr) error {
	code := interfaceCall(ptr, slotAsyncCancel, nil)
	return errorFor(code)
}
