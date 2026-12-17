package winrt

import (
	"errors"
	"testing"
)

// newTestRuntime returns a runtime with the bookkeeping of an open runtime and
// without the apartment thread.
func newTestRuntime() *Runtime {
	rt := &Runtime{
		objects: make(map[*objectRef]struct{}),
		subs:    make(map[*eventSubscription]struct{}),
		ops:     make(map[*AsyncOperation]struct{}),
	}
	rt.generation.Store(generationStart)
	return rt
}

// TestOwnRejectsEmptyReference reports that a reference of a closed callback
// cannot become an owned reference.
func TestOwnRejectsEmptyReference(t *testing.T) {
	rt := newTestRuntime()
	if _, err := rt.Own(Object{}); !errors.Is(err, ErrReleased) {
		t.Fatalf("Own of an empty reference = %v, want ErrReleased", err)
	}
}

// TestOwnKeepsAnOwnedReference reports that a reference that the caller already
// owns is handed back unchanged.
func TestOwnKeepsAnOwnedReference(t *testing.T) {
	rt := newTestRuntime()
	owned := rt.retain(0x1000, GUID{})
	got, err := rt.Own(owned)
	if err != nil {
		t.Fatalf("Own: %v", err)
	}
	if got.IID() != owned.IID() {
		t.Fatalf("Own returned another reference")
	}
}

// TestOwnConvertsABorrowedReference reports the bookkeeping of a reference that
// a callback handed over: the runtime tracks it, so Close releases it.
func TestOwnConvertsABorrowedReference(t *testing.T) {
	original := addRef
	addRef = func(uintptr) {}
	defer func() { addRef = original }()

	rt := newTestRuntime()
	object := Object{borrowed: 0x2000}
	got, err := rt.OwnAs(object, GUID{Data1: 0xABCD})
	if err != nil {
		t.Fatalf("OwnAs: %v", err)
	}
	if got.IID().Data1 != 0xABCD {
		t.Fatalf("OwnAs iid = %v", got.IID())
	}
	if len(rt.objects) != 1 {
		t.Fatalf("the runtime tracks %d references, want 1", len(rt.objects))
	}
}

// TestCallBorrowedRejectsAnOwnedReference reports that a method of a callback
// argument is only called through the borrowed path.
func TestCallBorrowedRejectsAnOwnedReference(t *testing.T) {
	rt := newTestRuntime()
	owned := rt.retain(0x3000, GUID{})
	if err := rt.CallBorrowed(owned, 6, nil); !errors.Is(err, ErrNotBorrowed) {
		t.Fatalf("CallBorrowed of an owned reference = %v, want ErrNotBorrowed", err)
	}
}
