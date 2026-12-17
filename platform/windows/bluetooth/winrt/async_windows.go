//go:build windows

//nolint:gosec // The WinRT ABI passes interface pointers to syscall.SyscallN.
package winrt

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"
	"unsafe"
)

// Vtable slots of the two views of one asynchronous operation.
//
// A factory method returns the IAsyncOperation view, whose own methods follow
// IUnknown and IInspectable at 6-8. IAsyncInfo is a separate view that
// QueryInterface returns; the status, error, cancel and close methods live at
// 6-10 of that view. The two views are not the same vtable, so every call must
// use the matching pointer.
const (
	// IAsyncOperation<T>, the pointer that a factory method returns.
	slotAsyncPutCompleted = 6
	slotAsyncGetCompleted = 7
	slotAsyncGetResults   = 8

	// IAsyncInfo, the view returned by QueryInterface for iidIAsyncInfo.
	slotAsyncID        = 6
	slotAsyncStatus    = 7
	slotAsyncErrorCode = 8
	slotAsyncCancel    = 9
)

// AsyncOperation is one IAsyncOperation<T> or IAsyncAction of a runtime.
type AsyncOperation struct {
	rt   *Runtime
	obj  Object
	info Object

	used atomic.Bool
}

// awaitTimeout bounds an await whose context carries no deadline of its own.
const awaitTimeout = 30 * time.Second

// asyncPollInterval is the pause between two get_Status reads. The completion
// delegate is not usable from this binding, so the wait polls the status.
const asyncPollInterval = 20 * time.Millisecond

// newOperation wraps the interface as an asynchronous operation.
func newOperation(object Object) *AsyncOperation {
	return &AsyncOperation{rt: object.ref.rt, obj: object}
}

// open acquires the IAsyncInfo view that carries the status methods.
func (o *AsyncOperation) open() error {
	if o.info.ref != nil {
		return nil
	}
	var info Object
	err := o.rt.Do(func() error {
		ptr := o.obj.livePtr()
		if ptr == 0 {
			return ErrReleased
		}
		value, err := queryInterface(ptr, iidIAsyncInfo)
		if err != nil {
			return err
		}
		info = o.rt.retain(value, iidIAsyncInfo)
		return nil
	})
	if err != nil {
		return err
	}
	o.info = info
	return nil
}

// Await waits for the operation and stores its result. It polls get_Status
// because the parameterized completion delegate cannot be registered from this
// binding. Each read runs on the apartment thread; a finished operation is read
// once more in finish.
func (o *AsyncOperation) Await(ctx context.Context, out Out) error {
	if o == nil || o.rt == nil {
		return ErrReleased
	}
	if o.used.Swap(true) {
		return ErrReleased
	}
	if err := o.open(); err != nil {
		_ = o.Release()
		return err
	}
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, awaitTimeout)
		defer cancel()
	}

	status, waitErr := o.wait(ctx)
	o.rt.tracef("await: wait ended (status=%s err=%v)", status, waitErr)
	finishErr := o.finish(waitErr != nil, status, out)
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

// wait polls the status of the operation until it leaves the started state, the
// context expires or the runtime closes.
func (o *AsyncOperation) wait(ctx context.Context) (AsyncStatus, error) {
	ticker := time.NewTicker(asyncPollInterval)
	defer ticker.Stop()
	for {
		status, err := o.status()
		if err != nil {
			return status, err
		}
		if status != AsyncStarted {
			return status, nil
		}
		select {
		case <-ctx.Done():
			return AsyncStarted, ctx.Err()
		case <-ticker.C:
		}
	}
}

// status reads the state of the operation on the apartment thread.
func (o *AsyncOperation) status() (AsyncStatus, error) {
	status := AsyncStarted
	err := o.rt.Do(func() error {
		ptr := o.info.livePtr()
		if ptr == 0 {
			return ErrReleased
		}
		value, err := readAsyncStatus(ptr)
		if err != nil {
			o.rt.tracef("await: get_Status failed: %v", err)
			return err
		}
		status = value
		return nil
	})
	return status, err
}

// finish reports the outcome and reads the result. An abandoned wait cancels
// the operation instead of waiting for it.
func (o *AsyncOperation) finish(abandoned bool, status AsyncStatus, out Out) error {
	return o.rt.Do(func() error {
		info := o.info.livePtr()
		if info == 0 {
			return ErrReleased
		}
		if abandoned {
			o.rt.tracef("finish: get_Status status=%s, cancel begin", status)
			err := cancelAsync(info)
			o.rt.tracef("finish: cancel hr=0x%08x", uint32(codeOfError(err)))
			return nil
		}

		switch status {
		case AsyncError:
			code, err := readAsyncError(info)
			if err != nil {
				o.rt.tracef("finish: get_ErrorCode failed: %v", err)
				return err
			}
			o.rt.tracef("finish: get_ErrorCode errorcode=0x%08x", uint32(code))
			return fmt.Errorf("%w: %w", ErrFailed, code)
		case AsyncCanceled:
			return ErrCanceled
		case AsyncCompleted:
			if out == nil {
				return nil
			}
			operation := o.obj.livePtr()
			if operation == 0 {
				return ErrReleased
			}
			err := callInterface(o.rt, operation, slotAsyncGetResults, out, nil)
			o.rt.tracef("finish: GetResults hr=0x%08x", uint32(codeOfError(err)))
			return err
		case AsyncStarted:
			return nil
		}
		return nil
	})
}

// Release drops the async info view and the operation.
func (o *AsyncOperation) Release() error {
	if o == nil {
		return ErrReleased
	}
	o.rt.forgetOperation(o)
	var first error
	if o.info.ref != nil {
		if err := o.info.Release(); err != nil && !errors.Is(err, ErrReleased) && !errors.Is(err, ErrClosed) {
			first = err
		}
	}
	if err := o.obj.Release(); err != nil && !errors.Is(err, ErrReleased) && !errors.Is(err, ErrClosed) && first == nil {
		first = err
	}
	return first
}

// detach has no completion handler to remove, because Await polls the status.
func (o *AsyncOperation) detach() error {
	return nil
}

// readAsyncStatus returns the state of the operation. The pointer must be the
// IAsyncInfo view.
func readAsyncStatus(ptr uintptr) (AsyncStatus, error) {
	var status int32
	code := interfaceCall(ptr, slotAsyncStatus, []uintptr{uintptr(unsafe.Pointer(&status))})
	if err := errorFor(code); err != nil {
		return AsyncStarted, err
	}
	return AsyncStatus(uint32(status)), nil
}

// readAsyncError returns the failure code of an operation that failed. The
// pointer must be the IAsyncInfo view.
func readAsyncError(ptr uintptr) (HResult, error) {
	var code int32
	hr := interfaceCall(ptr, slotAsyncErrorCode, []uintptr{uintptr(unsafe.Pointer(&code))})
	if err := errorFor(hr); err != nil {
		return HResultFail, err
	}
	return HResult(uint32(code)), nil
}

// cancelAsync asks the operation to stop. The pointer must be the IAsyncInfo
// view.
func cancelAsync(ptr uintptr) error {
	code := interfaceCall(ptr, slotAsyncCancel, nil)
	return errorFor(code)
}
