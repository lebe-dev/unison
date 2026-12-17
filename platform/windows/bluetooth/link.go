//go:build !btspike

package bluetooth

import (
	"context"
	"fmt"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// centralLink is the data plane of one dialed peer. It wraps the open GATT link
// of the central and fixes the ATT payload for the lifetime of the link.
type centralLink struct {
	peer *Peer
	mtu  int
}

// centralLink implements the shared link seam.
var _ platformbluetooth.Link = (*centralLink)(nil)

// newCentralLink wraps an open central peer.
func newCentralLink(peer *Peer) (*centralLink, error) {
	if peer == nil {
		return nil, corebt.ErrLinkLost
	}
	return &centralLink{
		peer: peer,
		mtu:  clampMTU(peer.MTU()),
	}, nil
}

// ID returns the in-process label of the peer.
func (l *centralLink) ID() string { return l.peer.ID() }

// MTU returns the clamped ATT payload of the link.
func (l *centralLink) MTU() int { return l.mtu }

// ReadFragment returns the next downlink fragment of the peer.
func (l *centralLink) ReadFragment(ctx context.Context) ([]byte, error) {
	return l.peer.ReadFragment(ctx)
}

// WriteFragment sends one uplink fragment of the peer.
func (l *centralLink) WriteFragment(ctx context.Context, fragment []byte) error {
	if len(fragment) > l.mtu {
		return fmt.Errorf("%w: %d > %d", corebt.ErrFragmentTooLarge, len(fragment), l.mtu)
	}
	return l.peer.WriteFragment(ctx, fragment)
}

// Close closes the GATT link.
func (l *centralLink) Close() error { return l.peer.Close() }
