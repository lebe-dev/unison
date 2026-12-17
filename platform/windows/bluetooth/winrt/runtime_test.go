package winrt

import (
	"errors"
	"strings"
	"sync"
	"testing"
)

// TestNewRuntime covers the start of the apartment and the closed state.
func TestNewRuntime(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if instance.Closed() {
		t.Fatal("a new runtime is closed")
	}
	if instance.Generation() != generationStart {
		t.Fatalf("generation = %d, want %d", instance.Generation(), generationStart)
	}
	if err := instance.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !instance.Closed() {
		t.Fatal("the runtime is not closed")
	}
	if instance.Generation() != generationStart+1 {
		t.Fatalf("generation = %d, want %d", instance.Generation(), generationStart+1)
	}
	if err := instance.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

// TestRuntimeDoesNotStartAfterClose covers a call on a closed runtime.
func TestRuntimeDoesNotStartAfterClose(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := instance.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	called := false
	err = instance.Do(func() error {
		called = true
		return nil
	})
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("Do error = %v, want ErrClosed", err)
	}
	if called {
		t.Fatal("the function ran on a closed runtime")
	}
	if err := instance.Do(nil); !errors.Is(err, ErrNilCall) {
		t.Fatalf("Do(nil) error = %v, want ErrNilCall", err)
	}
}

// TestRuntimeRunsOneFunctionAtATime covers the serialization of the apartment
// thread and the propagation of the result.
func TestRuntimeRunsOneFunctionAtATime(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() {
		if err := instance.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	var (
		mu      sync.Mutex
		active  int
		maxSeen int
		total   int
	)
	var group sync.WaitGroup
	for worker := 0; worker < 16; worker++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for call := 0; call < 8; call++ {
				if err := instance.Do(func() error {
					mu.Lock()
					active++
					if active > maxSeen {
						maxSeen = active
					}
					total++
					mu.Unlock()

					mu.Lock()
					active--
					mu.Unlock()
					return nil
				}); err != nil {
					t.Errorf("Do: %v", err)
					return
				}
			}
		}()
	}
	group.Wait()

	mu.Lock()
	defer mu.Unlock()
	if maxSeen != 1 {
		t.Fatalf("up to %d functions ran at once, want 1", maxSeen)
	}
	if total != 16*8 {
		t.Fatalf("ran %d functions, want %d", total, 16*8)
	}
}

// TestRuntimeReturnsCallError covers the error of a function.
func TestRuntimeReturnsCallError(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = instance.Close() }()

	want := errors.New("call failed")
	if err := instance.Do(func() error { return want }); !errors.Is(err, want) {
		t.Fatalf("Do error = %v, want %v", err, want)
	}
}

// TestRuntimeRecoversPanic covers a panicking function: the apartment thread
// has to survive it, because a panic there would end the daemon.
func TestRuntimeRecoversPanic(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = instance.Close() }()

	err = instance.Do(func() error { panic("broken call") })
	if err == nil || !strings.Contains(err.Error(), "broken call") {
		t.Fatalf("Do error = %v, want the panic value", err)
	}
	if err := instance.Do(func() error { return nil }); err != nil {
		t.Fatalf("the runtime did not survive the panic: %v", err)
	}
}

// TestRuntimeReleaseAllTracksObjects covers the bookkeeping that Close relies
// on: every recorded reference is released and forgotten.
func TestRuntimeReleaseAllTracksObjects(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	object := instance.retain(0, iidIInspectable)
	if !object.Valid() {
		t.Fatal("a recorded reference is not valid")
	}
	instance.mu.Lock()
	tracked := len(instance.objects)
	instance.mu.Unlock()
	if tracked != 1 {
		t.Fatalf("%d references tracked, want 1", tracked)
	}

	if err := instance.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	instance.mu.Lock()
	left := len(instance.objects)
	instance.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d references survived Close", left)
	}
	if object.Valid() {
		t.Fatal("the reference is still valid after Close")
	}
	if err := object.Release(); !errors.Is(err, ErrReleased) {
		t.Fatalf("Release error = %v, want ErrReleased", err)
	}
}
