package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// Limits and slices of one bearer.
const (
	// fragmentQueueSize bounds the characteristic values waiting for the
	// packet layer. A full queue drops the value, because a GATT notification
	// cannot be backpressured: the peer retransmits the lost datagram.
	fragmentQueueSize = 64
	// fragmentWindowSize is the number of fragments a link may hand to the
	// platform before the platform call returns the credit. It matches the
	// credit window of the packet layer.
	fragmentWindowSize = corebt.DefaultCredits
	// readSlice bounds one wait for a characteristic value.
	readSlice = 250 * time.Millisecond
	// writeSlice bounds one write to an acquired characteristic.
	writeSlice = 500 * time.Millisecond
	// preludeWait bounds the wait for the control report that precedes the
	// first fragment of an accepted link.
	preludeWait = 250 * time.Millisecond
)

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

// peripheralBearer is the data plane of one accepted link generation. It turns
// uplink writes into inbound fragments and downlink values into outbound ones.
//
// A new physical connection creates a new generation, so a value queued for a
// closed generation has no reader left. The payload is fixed when the link
// starts: a later control report does not renegotiate a running link.
type peripheralBearer struct {
	link *PeripheralLink
	log  *slog.Logger

	values chan []byte
	done   chan struct{}
	once   sync.Once
	window *fragmentWindow

	mtu       int
	peer      atomic.Int64
	dropped   atomic.Uint64
	loopDone  chan struct{}
	closeOnce sync.Once

	mu  sync.Mutex
	err error
}

// peripheralBearer implements the platform link.
var _ platformbluetooth.Link = (*peripheralBearer)(nil)

// newPeripheralBearer wraps one accepted link, applies the control report that
// precedes the first fragment and starts the read loop.
func newPeripheralBearer(link *PeripheralLink, log *slog.Logger) *peripheralBearer {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	bearer := &peripheralBearer{
		link:     link,
		log:      log,
		values:   make(chan []byte, fragmentQueueSize),
		done:     make(chan struct{}),
		window:   newFragmentWindow(),
		loopDone: make(chan struct{}),
	}
	bearer.prelude()
	bearer.mtu = bearer.negotiated()
	go bearer.loop()
	return bearer
}

// prelude reads the control report of the central, so the link knows the peer
// payload before the packet layer starts. A central that writes a fragment
// first keeps the value and is served at the default payload.
func (b *peripheralBearer) prelude() {
	write, err := b.link.Next(preludeWait)
	if err != nil {
		return
	}
	b.apply(write)
}

// apply handles one write of the central. A control value the layer does not
// know keeps the current payload: the control characteristic also carries
// messages the fragment path does not need.
func (b *peripheralBearer) apply(write PeripheralWrite) {
	switch write.Characteristic {
	case PeripheralControl:
		if payload, err := readReport(write.Value); err == nil {
			b.peer.Store(int64(payload))
		}
	case PeripheralUplink:
		b.push(write.Value)
	}
}

// negotiated returns the payload of the link: the smaller of the local ATT
// payload and the payload the central reported.
func (b *peripheralBearer) negotiated() int {
	payload := defaultPayload
	if reported := int(b.peer.Load()); reported > 0 {
		payload = reported
	}
	if own := b.link.MTU(); own > 0 && own < payload {
		payload = own
	}
	return payload
}

// loop turns the writes of the central into inbound fragments.
func (b *peripheralBearer) loop() {
	defer close(b.loopDone)
	for {
		if b.failed() {
			return
		}
		write, err := b.link.Next(readSlice)
		switch {
		case errors.Is(err, ErrPeripheralTimeout):
			continue
		case err != nil:
			b.fail(peripheralFailure(err))
			return
		}
		b.apply(write)
	}
}

// ID returns the in-process label of the peer.
func (b *peripheralBearer) ID() string { return b.link.ID() }

// MTU returns the ATT payload of the link.
func (b *peripheralBearer) MTU() int { return b.mtu }

// ReadFragment returns the next fragment of the central.
func (b *peripheralBearer) ReadFragment(ctx context.Context) ([]byte, error) {
	select {
	case value := <-b.values:
		return value, nil
	case <-b.done:
		return nil, b.failure()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// WriteFragment notifies one fragment to the central.
func (b *peripheralBearer) WriteFragment(ctx context.Context, fragment []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	switch {
	case len(fragment) == 0:
		return corebt.ErrShortFragment
	case len(fragment) > b.mtu:
		return fmt.Errorf("%w: %d > %d", corebt.ErrFragmentTooLarge, len(fragment), b.mtu)
	}
	if err := b.window.take(ctx, b.done, b.failure); err != nil {
		return err
	}
	defer b.window.release()

	err := b.link.Send(PeripheralDownlink, fragment)
	if err == nil {
		return nil
	}
	mapped := sendFailure(err)
	if !errors.Is(mapped, corebt.ErrQueueFull) {
		b.fail(mapped)
	}
	return mapped
}

// Close ends the generation and releases the link of the peripheral.
func (b *peripheralBearer) Close() error {
	b.closeOnce.Do(func() {
		b.fail(corebt.ErrClosed)
		<-b.loopDone
		_ = b.link.Close()
	})
	return nil
}

// push queues one fragment without blocking the read loop.
func (b *peripheralBearer) push(value []byte) {
	select {
	case b.values <- bytes.Clone(value):
	default:
		b.dropped.Add(1)
		b.log.Debug("bluetooth fragment dropped", "reason", corebt.CloseQueueFull.String())
	}
}

// fail stops the bearer with the first error.
func (b *peripheralBearer) fail(err error) {
	if err == nil {
		err = corebt.ErrLinkLost
	}
	b.once.Do(func() {
		b.mu.Lock()
		if b.err == nil {
			b.err = err
		}
		b.mu.Unlock()
		close(b.done)
	})
}

// failure returns the error that stopped the bearer.
func (b *peripheralBearer) failure() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.err
}

// failed reports whether the bearer stopped.
func (b *peripheralBearer) failed() bool {
	select {
	case <-b.done:
		return true
	default:
		return false
	}
}

// peripheralFailure maps an error of a peripheral link to the bearer error.
func peripheralFailure(err error) error {
	if errors.Is(err, ErrPeripheralClosed) {
		return corebt.ErrClosed
	}
	return corebt.ErrLinkLost
}

// sendFailure maps a notification failure to the bearer error. A link whose
// central is not subscribed cannot deliver fragments.
func sendFailure(err error) error {
	switch {
	case errors.Is(err, ErrPeripheralQueueFull):
		return corebt.ErrQueueFull
	case errors.Is(err, ErrPeripheralClosed):
		return corebt.ErrClosed
	case errors.Is(err, ErrPeripheralValue):
		return corebt.ErrFragmentTooLarge
	default:
		return corebt.ErrLinkLost
	}
}
