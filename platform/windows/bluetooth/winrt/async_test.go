package winrt

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestAsyncStateCompletesBeforeWait covers a completion that arrives before
// the wait starts.
func TestAsyncStateCompletesBeforeWait(t *testing.T) {
	state := newAsyncState()
	if state.current() != AsyncStarted {
		t.Fatalf("initial state = %v", state.current())
	}
	if !state.complete(AsyncCompleted) {
		t.Fatal("the first completion was ignored")
	}
	status, err := state.wait(context.Background(), make(chan struct{}))
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if status != AsyncCompleted {
		t.Fatalf("status = %v, want completed", status)
	}
}

// TestAsyncStateCompletesWhileWaiting covers a completion that wakes the wait.
func TestAsyncStateCompletesWhileWaiting(t *testing.T) {
	state := newAsyncState()
	done := make(chan AsyncStatus, 1)
	go func() {
		status, err := state.wait(context.Background(), make(chan struct{}))
		if err != nil {
			done <- AsyncStarted
			return
		}
		done <- status
	}()
	time.Sleep(10 * time.Millisecond)
	if !state.complete(AsyncCanceled) {
		t.Fatal("the completion was ignored")
	}
	select {
	case status := <-done:
		if status != AsyncCanceled {
			t.Fatalf("status = %v, want canceled", status)
		}
	case <-time.After(time.Second):
		t.Fatal("the wait did not wake up")
	}
}

// TestAsyncStateIgnoresLateCompletions covers a duplicate and a completion
// after close: both must not reach a link that is already gone.
func TestAsyncStateIgnoresLateCompletions(t *testing.T) {
	state := newAsyncState()
	if !state.complete(AsyncCompleted) {
		t.Fatal("the first completion was ignored")
	}
	if state.complete(AsyncError) {
		t.Fatal("a second completion was accepted")
	}
	if state.current() != AsyncCompleted {
		t.Fatalf("state = %v, want completed", state.current())
	}

	closed := newAsyncState()
	closed.close()
	if closed.complete(AsyncCompleted) {
		t.Fatal("a completion after close was accepted")
	}
}

// TestAsyncStateWaitDeadline covers the bounded wait.
func TestAsyncStateWaitDeadline(t *testing.T) {
	state := newAsyncState()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := state.wait(ctx, make(chan struct{}))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait error = %v, want the deadline", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("the wait took %s", elapsed)
	}
}

// TestAsyncStateWaitClosed covers a runtime that closes under a waiting
// operation.
func TestAsyncStateWaitClosed(t *testing.T) {
	state := newAsyncState()
	closed := make(chan struct{})
	close(closed)

	_, err := state.wait(context.Background(), closed)
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("wait error = %v, want ErrClosed", err)
	}
}

// TestAsyncStatusString covers the names of the states.
func TestAsyncStatusString(t *testing.T) {
	tests := map[AsyncStatus]string{
		AsyncStarted:   "started",
		AsyncCompleted: "completed",
		AsyncCanceled:  "canceled",
		AsyncError:     "error",
		AsyncStatus(9): "unknown",
	}
	for status, want := range tests {
		if got := status.String(); got != want {
			t.Fatalf("String() = %q, want %q", got, want)
		}
	}
}

// TestOperationWithoutRuntime covers the wrapper of an operation.
func TestOperationWithoutRuntime(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = instance.Close() }()

	object := instance.retain(0, iidIInspectable)
	op, err := object.Operation()
	if err != nil {
		t.Fatalf("Operation: %v", err)
	}
	instance.mu.Lock()
	tracked := len(instance.ops)
	instance.mu.Unlock()
	if tracked != 1 {
		t.Fatalf("%d operations tracked, want 1", tracked)
	}
	if err := op.Release(); err == nil {
		t.Log("the stub released the operation without a platform error")
	}
	instance.mu.Lock()
	tracked = len(instance.ops)
	instance.mu.Unlock()
	if tracked != 0 {
		t.Fatalf("%d operations tracked after Release, want 0", tracked)
	}
}

// TestAsyncStateCompleteNeverBlocks covers the contract of a completion handler:
// complete runs on the COM thread that delivered it and must return at once,
// even while another goroutine waits and even when the waiter is not scheduled.
func TestAsyncStateCompleteNeverBlocks(t *testing.T) {
	state := newAsyncState()
	waiting := make(chan struct{})
	go func() {
		close(waiting)
		_, _ = state.wait(context.Background(), make(chan struct{}))
	}()
	<-waiting

	returned := make(chan bool, 1)
	go func() { returned <- state.complete(AsyncCompleted) }()
	select {
	case delivered := <-returned:
		if !delivered {
			t.Fatal("the first completion was ignored")
		}
	case <-time.After(time.Second):
		t.Fatal("complete blocked while a waiter was waiting")
	}
}

// TestAsyncStateCompleteAfterClose covers a late delivery after Close: it must
// report that nothing was delivered instead of blocking or panicking.
func TestAsyncStateCompleteAfterClose(t *testing.T) {
	state := newAsyncState()
	state.close()
	if state.complete(AsyncCompleted) {
		t.Fatal("a completion after close was delivered")
	}
	status, err := state.wait(context.Background(), make(chan struct{}))
	if !errors.Is(err, context.Canceled) && err != nil {
		t.Fatalf("wait: %v", err)
	}
	if status != AsyncStarted {
		t.Fatalf("status = %v, want started", status)
	}
}
