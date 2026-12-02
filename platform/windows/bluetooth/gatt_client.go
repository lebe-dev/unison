//go:build !btspike

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

// Errors of the GATT client that do not carry a native value.
var (
	// errServiceMissing reports a peer without the Unison GATT service.
	errServiceMissing = errors.New("bluetooth: the peer does not serve the Unison service")
	// errCharacteristicMissing reports a peer without one of the four
	// characteristics.
	errCharacteristicMissing = errors.New("bluetooth: the peer is missing a characteristic")
	// errConnectTimeout reports a link that did not complete in time.
	errConnectTimeout = errors.New("bluetooth: the peer did not connect in time")
	// errPeerBusy reports a peer that refused the connection for now.
	errPeerBusy = errors.New("bluetooth: the peer is busy")
	// errGATTStatus reports a failed GATT operation.
	errGATTStatus = errors.New("bluetooth: the gatt operation failed")
)

// clientLink is the platform GATT link boundary. The Windows binding owns the
// WinRT objects; a fake implements it with plain values.
type clientLink interface {
	// MTU returns the ATT MTU that the platform reports.
	MTU() int
	// MTUChanged reports a new ATT MTU during the link.
	MTUChanged() <-chan int
	// Downlink returns the downlink values of the peer.
	Downlink() <-chan []byte
	// Control returns the control values of the peer.
	Control() <-chan []byte
	// LinkLost is closed when the platform reports a disconnect.
	LinkLost() <-chan struct{}
	// WriteUplink sends one value to the uplink characteristic.
	WriteUplink(ctx context.Context, value []byte) error
	// WriteControl sends one value to the control characteristic.
	WriteControl(ctx context.Context, value []byte) error
	// Close closes the link.
	Close() error
}

// Client is the GATT data plane of one peer.
//
// The client converts the platform ATT MTU to the usable payload, reports the
// payload on the control characteristic before the first fragment and lowers
// its limit when the platform negotiates a smaller MTU during the link.
type Client struct {
	link clientLink
	id   string

	mu      sync.Mutex
	payload int
	err     error

	done     chan struct{}
	stopOnce sync.Once
}

// newGATTClient wraps an open platform link, reports the ATT payload and starts the
// MTU watcher.
func newGATTClient(ctx context.Context, link clientLink, id string) (*Client, error) {
	if link == nil {
		return nil, corebt.ErrLinkLost
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client := &Client{
		link:    link,
		id:      id,
		payload: payloadFromMTU(link.MTU()),
		done:    make(chan struct{}),
	}

	report, err := corebt.EncodeMTUReport(client.payload)
	if err != nil {
		_ = link.Close()
		return nil, err
	}
	if err := link.WriteControl(ctx, report); err != nil {
		_ = link.Close()
		return nil, mapClientError(err)
	}

	go client.watchMTU()
	return client, nil
}

// payloadFromMTU converts an ATT MTU to the usable fragment payload.
func payloadFromMTU(mtu int) int {
	payload := mtu - 3
	switch {
	case payload < corebt.MinMTU:
		return corebt.MinMTU
	case payload > corebt.MaxMTU:
		return corebt.MaxMTU
	default:
		return payload
	}
}

// watchMTU applies the MTU changes and the disconnect of the platform link.
func (c *Client) watchMTU() {
	changes := c.link.MTUChanged()
	lost := c.link.LinkLost()
	for {
		select {
		case <-c.done:
			return
		case mtu, ok := <-changes:
			if !ok {
				changes = nil
				continue
			}
			c.lowerPayload(mtu)
		case <-lost:
			c.fail(corebt.ErrLinkLost)
			return
		}
	}
}

// lowerPayload treats a smaller MTU as the new limit. A larger value is
// ignored, because the initial report already used it.
func (c *Client) lowerPayload(mtu int) {
	payload := payloadFromMTU(mtu)
	c.mu.Lock()
	if payload < c.payload {
		c.payload = payload
	}
	c.mu.Unlock()
}

// MTU returns the usable ATT payload of the link.
func (c *Client) MTU() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.payload
}

// ID returns the opaque identity of the peer.
func (c *Client) ID() string { return c.id }

// ReadFragment returns the next downlink fragment.
func (c *Client) ReadFragment(ctx context.Context) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := c.failure(); err != nil {
		return nil, err
	}
	for {
		select {
		case <-c.done:
			return nil, c.failure()
		case <-ctx.Done():
			return nil, ctx.Err()
		case value, ok := <-c.link.Downlink():
			if !ok {
				return nil, corebt.ErrLinkLost
			}
			// A value that arrives after Close is dropped instead of handed
			// to a closed link.
			if err := c.failure(); err != nil {
				return nil, err
			}
			return bytes.Clone(value), nil
		}
	}
}

// WriteFragment sends one uplink fragment.
func (c *Client) WriteFragment(ctx context.Context, fragment []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := c.failure(); err != nil {
		return err
	}
	if len(fragment) > c.MTU() {
		return fmt.Errorf("%w: %d > %d", corebt.ErrFragmentTooLarge, len(fragment), c.MTU())
	}
	if err := c.link.WriteUplink(ctx, fragment); err != nil {
		mapped := mapClientError(err)
		if !errors.Is(mapped, context.Canceled) && !errors.Is(mapped, context.DeadlineExceeded) {
			c.fail(mapped)
		}
		return mapped
	}
	return nil
}

// WriteControl sends one value to the control characteristic.
func (c *Client) WriteControl(ctx context.Context, value []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := c.failure(); err != nil {
		return err
	}
	if err := c.link.WriteControl(ctx, value); err != nil {
		mapped := mapClientError(err)
		if !errors.Is(mapped, context.Canceled) && !errors.Is(mapped, context.DeadlineExceeded) {
			c.fail(mapped)
		}
		return mapped
	}
	return nil
}

// Close closes the link. A later notification is dropped.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.err == nil {
		c.err = corebt.ErrClosed
	}
	c.mu.Unlock()
	c.stop()
	return nil
}

// failure returns the reason the link ended, or nil while it runs.
func (c *Client) failure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// fail stops the client with the first error.
func (c *Client) fail(err error) {
	if err == nil {
		err = corebt.ErrLinkLost
	}
	c.mu.Lock()
	if c.err == nil {
		c.err = err
	}
	c.mu.Unlock()
	c.stop()
}

// stop closes the done channel and the platform link exactly once.
func (c *Client) stop() {
	c.stopOnce.Do(func() {
		close(c.done)
		_ = c.link.Close()
	})
}

// mapClientError maps a platform failure to the contract error. It never keeps
// a native value in the returned error.
func mapClientError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, errConnectTimeout):
		return fmt.Errorf("%w: %w", ports.ErrBluetoothBusy, errConnectTimeout)
	case errors.Is(err, errPeerBusy):
		return fmt.Errorf("%w: %w", ports.ErrBluetoothBusy, errPeerBusy)
	case errors.Is(err, errServiceMissing), errors.Is(err, errCharacteristicMissing), errors.Is(err, errGATTStatus):
		return fmt.Errorf("%w: %w", corebt.ErrLinkLost, err)
	case errors.Is(err, corebt.ErrLinkLost), errors.Is(err, corebt.ErrClosed),
		errors.Is(err, ports.ErrBluetoothBusy), errors.Is(err, ports.ErrBluetoothPermission),
		errors.Is(err, ports.ErrBluetoothOff), errors.Is(err, ports.ErrBluetoothUnsupported):
		return err
	default:
		return corebt.ErrLinkLost
	}
}
