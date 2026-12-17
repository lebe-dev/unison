package node

import (
	"errors"
	"net"
	"sync"

	"github.com/lebe-dev/unison/core/identity"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/transport"
)

// bearerPath is the packet transport of one direct bearer. The local network
// bearer lives while the node runs; a Bluetooth bearer belongs to one physical
// link and is released together with its connection.
type bearerPath struct {
	path     model.Path
	shared   *transport.Shared
	listener *transport.Listener
	dialer   *transport.Dialer
	// radio is the physical Bluetooth link of a per-link bearer.
	radio ports.BluetoothLink
	once  sync.Once
}

// openUDPBearer binds a QUIC transport, a listener and a dialer to a UDP
// socket. Outgoing connections leave from the listener port, so a peer that
// accepted a connection learns an address it can dial back.
func openUDPBearer(pc net.PacketConn, id *identity.Identity, ver transport.PeerVerifier, cfg transport.Config) (*bearerPath, error) {
	shared, err := transport.NewShared(pc)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}
	listener, err := shared.Listener(id, ver, cfg)
	if err != nil {
		_ = shared.Close()
		return nil, err
	}
	dialer, err := shared.Dialer(id, ver, cfg)
	if err != nil {
		_ = listener.Close()
		_ = shared.Close()
		return nil, err
	}
	return &bearerPath{path: model.PathLAN, shared: shared, listener: listener, dialer: dialer}, nil
}

// openBluetoothBearer binds a QUIC transport to the main channel of a
// Bluetooth link. An incoming link serves a listener, an outgoing one a
// dialer; the physical link carries exactly one peer, so the bearer is released
// with its connection.
func openBluetoothBearer(link ports.BluetoothLink, id *identity.Identity, ver transport.PeerVerifier, cfg transport.Config, incoming bool) (*bearerPath, error) {
	if link == nil {
		return nil, errors.New("node: nil bluetooth link")
	}
	pc, err := link.OpenMain()
	if err != nil {
		_ = link.Close()
		return nil, err
	}
	shared, err := transport.NewShared(pc)
	if err != nil {
		_ = link.Close()
		return nil, err
	}
	b := &bearerPath{path: model.PathBluetooth, shared: shared, radio: link}
	if incoming {
		b.listener, err = shared.Listener(id, ver, cfg)
	} else {
		b.dialer, err = shared.Dialer(id, ver, cfg)
	}
	if err != nil {
		b.close()
		return nil, err
	}
	return b, nil
}

// close releases the bearer once. A Bluetooth bearer also closes its physical
// link, since the packet channel and the radio link are separate resources.
func (b *bearerPath) close() {
	b.once.Do(func() {
		if b.listener != nil {
			_ = b.listener.Close()
		}
		if b.dialer != nil {
			_ = b.dialer.Close()
		}
		if b.shared != nil {
			_ = b.shared.Close()
		}
		if b.radio != nil {
			_ = b.radio.Close()
		}
	})
}

// release returns the idempotent close of the bearer.
func (b *bearerPath) release() func() {
	return b.close
}
