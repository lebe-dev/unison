//go:build !windows

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// TestFragmentLinkWriteValidation checks the fragment bounds and the send
// credit of a link.
func TestFragmentLinkWriteValidation(t *testing.T) {
	link := newFragmentLink(nil)
	ctx := context.Background()
	var sent []byte
	send := func(_ context.Context, fragment []byte) error {
		sent = append([]byte(nil), fragment...)
		return nil
	}

	if err := link.write(ctx, nil, 20, send); !errors.Is(err, corebt.ErrShortFragment) {
		t.Fatalf("write of an empty fragment = %v, want ErrShortFragment", err)
	}
	if err := link.write(ctx, make([]byte, 21), 20, send); !errors.Is(err, corebt.ErrFragmentTooLarge) {
		t.Fatalf("write above the MTU = %v, want ErrFragmentTooLarge", err)
	}
	fragment := []byte("fragment")
	if err := link.write(ctx, fragment, 20, send); err != nil {
		t.Fatalf("write: %v", err)
	}
	if !bytes.Equal(sent, fragment) {
		t.Fatalf("sent %q, want %q", sent, fragment)
	}
	if got := len(link.window.slots); got != 0 {
		t.Fatalf("the write kept %d credits", got)
	}
}

// TestFragmentWindowWait checks that waiting for a credit respects the link
// failure and the context.
func TestFragmentWindowWait(t *testing.T) {
	window := newFragmentWindow()
	done := make(chan struct{})
	failure := errors.New("link failed")
	for i := 0; i < fragmentWindowSize; i++ {
		if err := window.take(context.Background(), done, func() error { return failure }); err != nil {
			t.Fatalf("take %d: %v", i, err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := window.take(ctx, done, func() error { return failure }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("take with a full window and canceled context = %v", err)
	}
	close(done)
	if err := window.take(context.Background(), done, func() error { return failure }); !errors.Is(err, failure) {
		t.Fatalf("take on a failed link = %v, want %v", err, failure)
	}
	window.release()
	window.release()
	if got := len(window.slots); got != fragmentWindowSize-2 {
		t.Fatalf("release left %d credits, want %d", got, fragmentWindowSize-2)
	}
}

// TestFragmentLinkQueue checks the bounded inbound queue and the copy of the
// queued value.
func TestFragmentLinkQueue(t *testing.T) {
	link := newFragmentLink(nil)
	link.push(nil, nil)
	if got := len(link.values); got != 0 {
		t.Fatalf("an empty value was queued: %d", got)
	}

	value := []byte("first")
	link.push(value, nil)
	value[0] = 'X'
	first, err := link.read(context.Background())
	if err != nil || string(first) != "first" {
		t.Fatalf("read = %q, %v; want the pushed copy", first, err)
	}

	for i := 1; i <= fragmentQueueSize; i++ {
		link.push([]byte{byte(i)}, nil)
	}
	link.push([]byte("overflow"), nil)
	if got := link.dropped.Load(); got != 1 {
		t.Fatalf("dropped values = %d, want 1", got)
	}
	if got := len(link.values); got != fragmentQueueSize {
		t.Fatalf("queue holds %d values, want %d", got, fragmentQueueSize)
	}
}

// TestFragmentLinkFailOnce checks that the first failure stops the link and
// runs the hook once.
func TestFragmentLinkFailOnce(t *testing.T) {
	calls := 0
	link := newFragmentLink(func() { calls++ })
	first := errors.New("first failure")
	link.fail(first)
	link.fail(errors.New("second failure"))
	if calls != 1 {
		t.Fatalf("failure hook calls = %d, want 1", calls)
	}
	if !link.failed() {
		t.Fatal("the link did not report the failure")
	}
	if !errors.Is(link.failure(), first) {
		t.Fatalf("failure = %v, want %v", link.failure(), first)
	}
	if _, err := link.read(context.Background()); !errors.Is(err, first) {
		t.Fatalf("read = %v, want %v", err, first)
	}

	closed := newFragmentLink(nil)
	closed.fail(nil)
	if !errors.Is(closed.failure(), corebt.ErrLinkLost) {
		t.Fatalf("failure without an error = %v, want ErrLinkLost", closed.failure())
	}
}

// TestFragmentLinkReadContext stops a read when the context ends.
func TestFragmentLinkReadContext(t *testing.T) {
	link := newFragmentLink(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := link.read(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("read = %v, want context.Canceled", err)
	}
}
