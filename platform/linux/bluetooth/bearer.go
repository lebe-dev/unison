package bluetooth

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// readSlice bounds one wait for a characteristic value.
const readSlice = 250 * time.Millisecond

// preludeWait bounds the wait for the control report that precedes the first
// fragment of an accepted link.
const preludeWait = 250 * time.Millisecond

// peripheralBearer is the data plane of one accepted link generation. It turns
// uplink writes into inbound fragments and downlink values into outbound ones.
//
// A new physical connection creates a new generation, so a value queued for a
// closed generation has no reader left. The payload is fixed when the link
// starts: a later control report does not renegotiate a running link.
type peripheralBearer struct {
	link      *PeripheralLink
	log       *slog.Logger
	fragments *fragmentLink

	mtu       int
	peer      atomic.Int64
	loopDone  chan struct{}
	closeOnce sync.Once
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
		link:      link,
		log:       log,
		fragments: newFragmentLink(nil),
		loopDone:  make(chan struct{}),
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
		b.fragments.push(write.Value, b.log)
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
		if b.fragments.failed() {
			return
		}
		write, err := b.link.Next(readSlice)
		switch {
		case errors.Is(err, ErrPeripheralTimeout):
			continue
		case err != nil:
			b.fragments.fail(peripheralFailure(err))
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
	return b.fragments.read(ctx)
}

// WriteFragment notifies one fragment to the central.
func (b *peripheralBearer) WriteFragment(ctx context.Context, fragment []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return b.fragments.write(ctx, fragment, b.mtu, b.send)
}

// send notifies one fragment on the downlink characteristic.
func (b *peripheralBearer) send(_ context.Context, fragment []byte) error {
	err := b.link.Send(PeripheralDownlink, fragment)
	if err == nil {
		return nil
	}
	mapped := sendFailure(err)
	if !errors.Is(mapped, corebt.ErrQueueFull) {
		b.fragments.fail(mapped)
	}
	return mapped
}

// Close ends the generation and releases the link of the peripheral.
func (b *peripheralBearer) Close() error {
	b.closeOnce.Do(func() {
		b.fragments.fail(corebt.ErrClosed)
		<-b.loopDone
		_ = b.link.Close()
	})
	return nil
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
