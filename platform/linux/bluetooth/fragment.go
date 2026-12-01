package bluetooth

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// fragmentQueueSize bounds the characteristic values waiting for the packet
// layer. A full queue drops the value, because a GATT notification cannot be
// backpressured: the peer retransmits the lost datagram.
const fragmentQueueSize = 64

// fragmentWindowSize is the number of fragments a link may hand to the platform
// before the platform call returns the credit. It matches the credit window of
// the packet layer.
const fragmentWindowSize = corebt.DefaultCredits

// fragmentWindow is the send credit of one link. A fragment keeps its credit
// until the platform call that carried it returned.
type fragmentWindow struct{ slots chan struct{} }

// newFragmentWindow returns an empty window with room for fragmentWindowSize
// fragments.
func newFragmentWindow() *fragmentWindow {
	return &fragmentWindow{slots: make(chan struct{}, fragmentWindowSize)}
}

// take reserves one credit. It returns the link error when the link stops.
func (w *fragmentWindow) take(ctx context.Context, done <-chan struct{}, failure func() error) error {
	select {
	case w.slots <- struct{}{}:
		return nil
	case <-done:
		return failure()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// release returns one credit.
func (w *fragmentWindow) release() {
	select {
	case <-w.slots:
	default:
	}
}

// fragmentLink is the inbound queue, the send credit and the failure state
// shared by the central and the peripheral bearer.
type fragmentLink struct {
	values  chan []byte
	done    chan struct{}
	window  *fragmentWindow
	dropped atomic.Uint64
	once    sync.Once

	// onFail releases the resources of the role that owns the link. It runs
	// once, after the link reported its failure.
	onFail func()

	mu  sync.Mutex
	err error
}

// newFragmentLink returns an empty link. onFail may be nil.
func newFragmentLink(onFail func()) *fragmentLink {
	return &fragmentLink{
		values: make(chan []byte, fragmentQueueSize),
		done:   make(chan struct{}),
		window: newFragmentWindow(),
		onFail: onFail,
	}
}

// read returns the next inbound fragment, the failure of the link or the error
// of ctx.
func (l *fragmentLink) read(ctx context.Context) ([]byte, error) {
	select {
	case value := <-l.values:
		return value, nil
	case <-l.done:
		return nil, l.failure()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// write sends one fragment after taking one send credit. send carries the
// fragment on the path of the role that owns the link.
func (l *fragmentLink) write(ctx context.Context, fragment []byte, mtu int, send func(context.Context, []byte) error) error {
	switch {
	case len(fragment) == 0:
		return corebt.ErrShortFragment
	case len(fragment) > mtu:
		return fmt.Errorf("%w: %d > %d", corebt.ErrFragmentTooLarge, len(fragment), mtu)
	}
	if err := l.window.take(ctx, l.done, l.failure); err != nil {
		return err
	}
	defer l.window.release()
	return send(ctx, fragment)
}

// push queues one inbound fragment without waiting for the reader. An empty
// value is not a fragment and is ignored.
func (l *fragmentLink) push(value []byte, log *slog.Logger) {
	if len(value) == 0 {
		return
	}
	select {
	case l.values <- bytes.Clone(value):
	default:
		l.dropped.Add(1)
		if log != nil {
			log.Debug("bluetooth fragment dropped",
				"reason", corebt.CloseQueueFull.String(),
				"dropped_total", l.dropped.Load())
		}
	}
}

// fail stops the link with the first error and runs the failure hook once.
func (l *fragmentLink) fail(err error) {
	if err == nil {
		err = corebt.ErrLinkLost
	}
	l.once.Do(func() {
		l.mu.Lock()
		if l.err == nil {
			l.err = err
		}
		l.mu.Unlock()
		close(l.done)
		if l.onFail != nil {
			l.onFail()
		}
	})
}

// failure returns the error that stopped the link.
func (l *fragmentLink) failure() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

// failed reports whether the link stopped.
func (l *fragmentLink) failed() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}
