//go:build !windows

package winrt

import "context"

// AsyncOperation is one IAsyncOperation<T> or IAsyncAction of a runtime. The
// stub holds no completion handler, because it has no COM.
type AsyncOperation struct {
	rt    *Runtime
	obj   Object
	state *asyncState
}

// newOperation wraps the interface as an asynchronous operation.
func newOperation(object Object) *AsyncOperation {
	return &AsyncOperation{rt: object.ref.rt, obj: object, state: newAsyncState()}
}

// Await reports ErrUnsupported.
func (o *AsyncOperation) Await(_ context.Context, _ Out) error {
	return ErrUnsupported
}

// Release stops tracking the operation.
func (o *AsyncOperation) Release() error {
	if o == nil {
		return ErrReleased
	}
	o.rt.forgetOperation(o)
	o.state.close()
	return ErrUnsupported
}

// detach has no handler to remove.
func (o *AsyncOperation) detach() error { return nil }
