//go:build !btspike

package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// linkReadSlice bounds one wait for a peripheral write.
const linkReadSlice = 250 * time.Millisecond

// peripheralLink is the data plane of one accepted client generation. Uplink
// writes become inbound fragments and downlink notifications become outbound
// fragments. Control writes are consumed for the MTU and are not fragments.
type peripheralLink struct {
	link      *PeripheralLink
	mtu       int
	closeOnce sync.Once
}

// peripheralLink implements the shared link seam.
var _ platformbluetooth.Link = (*peripheralLink)(nil)

// wrapPeripheralLink wraps one accepted peripheral link.
func wrapPeripheralLink(link *PeripheralLink) (*peripheralLink, error) {
	if link == nil {
		return nil, corebt.ErrLinkLost
	}
	return &peripheralLink{
		link: link,
		mtu:  clampMTU(link.MTU()),
	}, nil
}

// ID returns the in-process label of the client.
func (l *peripheralLink) ID() string { return l.link.ID() }

// MTU returns the clamped ATT payload of the link.
func (l *peripheralLink) MTU() int { return l.mtu }

// ReadFragment returns the next uplink fragment of the central.
func (l *peripheralLink) ReadFragment(ctx context.Context) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		write, err := l.link.Next(linkReadSlice)
		switch {
		case errors.Is(err, ErrPeripheralTimeout):
			continue
		case err != nil:
			return nil, peripheralReadFailure(err)
		}
		if write.Characteristic == CharacteristicControl {
			continue
		}
		return write.Value, nil
	}
}

// WriteFragment notifies one downlink fragment to the central.
func (l *peripheralLink) WriteFragment(ctx context.Context, fragment []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(fragment) == 0 || len(fragment) > l.mtu {
		return fmt.Errorf("%w: %d > %d", corebt.ErrFragmentTooLarge, len(fragment), l.mtu)
	}
	if err := l.link.Send(CharacteristicDownlink, fragment); err != nil {
		return peripheralWriteFailure(err)
	}
	return nil
}

// Close ends the link generation. The physical connection belongs to Windows.
func (l *peripheralLink) Close() error {
	l.closeOnce.Do(func() {
		_ = l.link.Close()
	})
	return nil
}

// peripheralReadFailure maps an ended peripheral generation to the link error.
func peripheralReadFailure(err error) error {
	if errors.Is(err, ErrPeripheralClosed) {
		return corebt.ErrClosed
	}
	return corebt.ErrLinkLost
}

// peripheralWriteFailure maps a notification failure to the link error. A link
// whose central is not subscribed cannot deliver fragments.
func peripheralWriteFailure(err error) error {
	switch {
	case errors.Is(err, ErrPeripheralQueueFull):
		return corebt.ErrQueueFull
	case errors.Is(err, ErrPeripheralClosed):
		return corebt.ErrClosed
	case errors.Is(err, ErrPeripheralValue):
		return corebt.ErrFragmentTooLarge
	case errors.Is(err, ErrPeripheralNotSubscribed):
		return corebt.ErrLinkLost
	default:
		return corebt.ErrLinkLost
	}
}
