package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/pairing"
	"github.com/lebe-dev/unison/core/ports"
)

// PairingCandidate is a device that is open for pairing on one bearer.
type PairingCandidate struct {
	// Addr is the address to pass to StartPairing.
	Addr string
	// Endpoint is the typed address of the candidate on its bearer.
	Endpoint Endpoint
	// TXT is the service metadata of the candidate.
	TXT map[string]string
	// FirstSeen is when the candidate was discovered.
	FirstSeen time.Time
}

// pairingWindow is the open pairing window of the node.
type pairingWindow struct {
	window     *pairing.Window
	ctx        context.Context
	cancel     context.CancelFunc
	candidates map[string]PairingCandidate
	// bluetooth carries the pairing channel of Bluetooth links. It is nil
	// without a radio.
	bluetooth *bluetoothPairing
}

// OpenPairing opens a pairing window that proposes role to the devices it
// pairs with. The window closes on timeout, on ClosePairing or when the node
// stops.
func (n *Node) OpenPairing(role model.Role) error {
	if err := n.usable(); err != nil {
		return err
	}
	if role != model.RolePersonal && role != model.RoleFriends {
		return fmt.Errorf("node: role %s cannot be proposed", role)
	}

	attachBluetooth := n.bluetoothPairingAllowed(n.ctx)
	n.mu.Lock()
	if n.pairing != nil {
		n.mu.Unlock()
		return ErrPairingOpen
	}
	ctx, cancel := context.WithCancel(n.ctx)
	pw := &pairingWindow{
		ctx:        ctx,
		cancel:     cancel,
		candidates: make(map[string]PairingCandidate),
	}
	if attachBluetooth {
		pw.bluetooth = newBluetoothPairing(n)
	}
	n.pairing = pw
	n.mu.Unlock()

	var pairRelay pairing.Relay
	if n.relayOn.Load() && n.relayAllowed() {
		pairRelay = &pairingRelay{node: n}
	}
	var pairBluetooth pairing.BluetoothBearer
	if pw.bluetooth != nil {
		pairBluetooth = pw.bluetooth
	}

	window, err := pairing.Open(ctx, pairing.Options{
		Identity:     n.identity,
		Trust:        n.announcedTrust(),
		Discovery:    pairingDiscovery{Discovery: n.cfg.Discovery},
		Name:         n.Name(),
		Platform:     n.cfg.Platform,
		Role:         role,
		Clock:        n.clock,
		Logger:       n.log,
		ListenPacket: n.listenPairing,
		Config:       n.cfg.Transport,
		Relay:        pairRelay,
		Bluetooth:    pairBluetooth,
	})
	if err != nil {
		cancel()
		if pw.bluetooth != nil {
			pw.bluetooth.close()
		}
		n.mu.Lock()
		if n.pairing == pw {
			n.pairing = nil
		}
		n.mu.Unlock()
		return err
	}

	n.mu.Lock()
	pw.window = window
	n.mu.Unlock()

	n.updateBluetoothMetadata(ctx)
	n.spawn(func() { n.watchPairing(pw, window) })
	return nil
}

// bluetoothPairingAllowed reports whether a pairing window may attach the
// Bluetooth bearer. A disabled path attaches nothing, so no scan, advertisement
// or connection starts for pairing.
func (n *Node) bluetoothPairingAllowed(ctx context.Context) bool {
	if n.bt == nil {
		return false
	}
	enabled, err := n.BluetoothEnabled(ctx)
	if err != nil {
		n.log.Debug("reading the Bluetooth setting for pairing failed", "error", err)
		return false
	}
	return enabled
}

// ClosePairing closes the pairing window. It is safe to call when no window is
// open.
func (n *Node) ClosePairing() error {
	n.mu.Lock()
	pw := n.pairing
	n.pairing = nil
	n.mu.Unlock()

	if pw == nil {
		return nil
	}
	if pw.cancel != nil {
		pw.cancel()
	}
	if pw.window == nil {
		return nil
	}
	err := pw.window.Close()
	n.updateBluetoothMetadata(n.ctx)
	return err
}

// PairingDeadline returns when the window closes and whether a window is open.
func (n *Node) PairingDeadline() (time.Time, bool) {
	pw := n.pairingWindow()
	if pw == nil {
		return time.Time{}, false
	}
	return pw.window.Deadline(), true
}

// PairingAddr returns the address of the pairing listener. It is nil when no
// window is open.
func (n *Node) PairingAddr() net.Addr {
	pw := n.pairingWindow()
	if pw == nil {
		return nil
	}
	return pw.window.Addr()
}

// ExtendPairing restarts the auto-close timer of the window.
func (n *Node) ExtendPairing() error {
	pw := n.pairingWindow()
	if pw == nil {
		return ErrPairingClosed
	}
	return pw.window.Extend()
}

// PairingQR returns the pairing code of the open window. addrs are the addresses
// of the pairing listener that the scanning device can reach; a listener bound to
// a wildcard address is replaced by the addresses of the local interfaces. A
// running Bluetooth radio adds the locator of the window, so the code also works
// when no address is reachable. The code carries a one time token, so it must
// not be logged or stored.
func (n *Node) PairingQR(addrs ...string) (pairing.QR, error) {
	pw := n.pairingWindow()
	if pw == nil {
		return pairing.QR{}, ErrPairingClosed
	}
	code, err := pw.window.QR(addrs...)
	if err != nil {
		return pairing.QR{}, err
	}
	// A locator that no running radio publishes does not help the scanning
	// device, so the code keeps only the addresses then.
	if code.Locator != nil && !n.bluetoothRunning() {
		code.Locator = nil
		if len(code.Addrs) == 0 {
			return pairing.QR{}, pairing.ErrBearerUnavailable
		}
	}
	return code, nil
}

// ScanPairingQR pairs this device with the device of a pairing code. The
// exchange runs in the background and reports through the events. The scanning
// device accepted the pair by reading the code, so only the device that showed
// the code asks its user.
func (n *Node) ScanPairingQR(uri string) error {
	if err := n.usable(); err != nil {
		return err
	}
	code, err := pairing.ParseQR(uri)
	if err != nil {
		return err
	}

	n.spawn(func() {
		opts := pairing.Options{
			Identity:     n.identity,
			Trust:        n.announcedTrust(),
			Name:         n.Name(),
			Platform:     n.cfg.Platform,
			Clock:        n.clock,
			Logger:       n.log,
			ListenPacket: n.listenPairing,
			Config:       n.cfg.Transport,
		}
		if len(code.Locator) > 0 && n.bluetoothPairingAllowed(n.ctx) {
			bearer := newBluetoothPairing(n)
			defer bearer.close()
			opts.Bluetooth = bearer
		}
		ctx, cancel := context.WithTimeout(n.ctx, pairing.DefaultRequestTimeout)
		defer cancel()
		if err := pairing.Scan(ctx, opts, uri, n.pairingEvent); err != nil && n.ctx.Err() == nil {
			n.log.Info("pairing code scan failed", "error", err)
		}
	})
	return nil
}

// PairingCandidates returns the discovered devices that are open for pairing.
func (n *Node) PairingCandidates() []PairingCandidate {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.pairing == nil {
		return nil
	}
	candidates := make([]PairingCandidate, 0, len(n.pairing.candidates))
	for _, candidate := range n.pairing.candidates {
		candidates = append(candidates, candidate)
	}
	slices.SortFunc(candidates, func(a, b PairingCandidate) int {
		return strings.Compare(a.Addr, b.Addr)
	})
	return candidates
}

// FindPairingCandidate returns the discovered pairing candidate at addr. A
// candidate may name a bearer without an address syntax, such as a Bluetooth
// link label.
func (n *Node) FindPairingCandidate(addr string) (PairingCandidate, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.pairing == nil || addr == "" {
		return PairingCandidate{}, false
	}
	candidate, ok := n.pairing.candidates[addr]
	return candidate, ok
}

// StartPairing starts a pairing exchange with the candidate address. The
// exchange runs in the background and reports through the events. A discovered
// candidate keeps its typed endpoint, so an address that came from the
// Bluetooth discovery is dialed over Bluetooth.
func (n *Node) StartPairing(addr string) error {
	if addr == "" {
		return errors.New("node: empty pairing address")
	}
	candidate := n.pairingCandidate(addr)
	pw := n.pairingWindow()
	if pw == nil {
		return ErrPairingClosed
	}
	n.dialPairing(pw, candidate)
	return nil
}

// StartPairingEndpoint starts a pairing exchange with a typed endpoint. It is
// the address form for a caller that already knows the bearer.
func (n *Node) StartPairingEndpoint(endpoint Endpoint) error {
	if endpoint.Kind == EndpointUnknown || endpoint.Addr == nil {
		return errors.New("node: empty pairing endpoint")
	}
	pw := n.pairingWindow()
	if pw == nil {
		return ErrPairingClosed
	}
	candidate := pairing.Candidate{
		Bearer: pairingBearer(endpoint),
		Addr:   endpoint.Addr.String(),
	}
	n.dialPairing(pw, candidate)
	return nil
}

// dialPairing runs one exchange of the window in the background.
func (n *Node) dialPairing(pw *pairingWindow, candidate pairing.Candidate) {
	n.spawn(func() {
		if err := pw.window.DialCandidate(pw.ctx, candidate); err != nil && pw.ctx.Err() == nil {
			n.log.Info("pairing exchange failed", "bearer", candidate.Bearer, "error", err)
		}
	})
}

// pairingCandidate returns the typed candidate of a discovered address, or a
// local network candidate for an address that was entered by hand.
func (n *Node) pairingCandidate(addr string) pairing.Candidate {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.pairing != nil {
		if candidate, ok := n.pairing.candidates[addr]; ok {
			return pairing.Candidate{
				Bearer: pairingBearer(candidate.Endpoint),
				Addr:   candidate.Addr,
				TXT:    candidate.TXT,
			}
		}
	}
	if pairing.IsRelayAddr(addr) {
		return pairing.Candidate{Bearer: pairing.BearerRelay, Addr: addr}
	}
	return pairing.Candidate{Bearer: pairing.BearerUDP, Addr: addr}
}

// pairingBearer maps a live endpoint to the bearer of the pairing window.
func pairingBearer(endpoint Endpoint) pairing.Bearer {
	switch endpoint.Kind {
	case EndpointBluetooth:
		return pairing.BearerBluetooth
	case EndpointRelay:
		return pairing.BearerRelay
	default:
		return pairing.BearerUDP
	}
}

// ConfirmPairing accepts the request of the device.
func (n *Node) ConfirmPairing(ctx context.Context, id model.DeviceID) error {
	pw := n.pairingWindow()
	if pw == nil {
		return ErrPairingClosed
	}
	return pw.window.Confirm(ctx, id)
}

// RejectPairing refuses the request of the device.
func (n *Node) RejectPairing(ctx context.Context, id model.DeviceID) error {
	pw := n.pairingWindow()
	if pw == nil {
		return ErrPairingClosed
	}
	return pw.window.Reject(ctx, id)
}

// pairingWindow returns the open window, or nil.
func (n *Node) pairingWindow() *pairingWindow {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.pairing == nil || n.pairing.window == nil {
		return nil
	}
	return n.pairing
}

// watchPairing forwards the window events until the window closes.
func (n *Node) watchPairing(pw *pairingWindow, window *pairing.Window) {
	for event := range window.Events() {
		n.pairingWindowEvent(pw, event)
	}

	if pw.bluetooth != nil {
		pw.bluetooth.close()
	}
	n.mu.Lock()
	if n.pairing == pw {
		n.pairing = nil
	}
	n.mu.Unlock()
	pw.cancel()
	n.updateBluetoothMetadata(n.ctx)
}

// pairingWindowEvent publishes one event of the open window.
func (n *Node) pairingWindowEvent(pw *pairingWindow, event pairing.Event) {
	switch event.Kind {
	case pairing.EventCandidate:
		n.rememberPairingCandidate(pw, event)
		n.publish(Event{Kind: EventPairingCandidate, Addr: event.Addr})
	case pairing.EventClosed:
		n.publish(Event{Kind: EventPairingClosed})
	default:
		n.pairingEvent(event)
	}
}

// pairingEvent publishes one event of a pairing exchange.
func (n *Node) pairingEvent(event pairing.Event) {
	switch event.Kind {
	case pairing.EventRequest:
		n.log.Info("pairing request", "peer", event.DeviceID, "role", event.Role.String(),
			"method", event.Method)
		n.publish(Event{
			Kind:     EventPairingRequest,
			Peer:     event.DeviceID,
			Name:     event.Name,
			Platform: event.Platform,
			Role:     event.Role,
			SAS:      event.SAS,
			Method:   event.Method,
		})
	case pairing.EventPaired:
		n.log.Info("pairing completed", "peer", event.DeviceID, "role", event.Role.String(),
			"method", event.Method)
		n.publish(Event{
			Kind:     EventPairingPaired,
			Peer:     event.DeviceID,
			Name:     event.Name,
			Platform: event.Platform,
			Role:     event.Role,
			SAS:      event.SAS,
			Method:   event.Method,
		})
		n.advertise(n.ctx)
		n.syncLinks()
		if n.gossip != nil {
			n.gossip.Notify(n.ctx)
		}
	case pairing.EventFailed:
		n.log.Info("pairing exchange failed", "peer", event.DeviceID,
			"method", event.Method, "error", event.Err)
		n.publish(Event{
			Kind:          EventPairingFailed,
			Peer:          event.DeviceID,
			Name:          event.Name,
			Platform:      event.Platform,
			Role:          event.Role,
			Method:        event.Method,
			Version:       event.ProtocolVersion,
			ProtocolNewer: event.ProtocolNewer,
			ProtocolOlder: event.ProtocolOlder,
			Err:           event.Err,
		})
	}
}

// syncLinks starts the connection loops of every stored device and retries the
// discovered addresses. It runs after a pair, which may have added the devices
// of the group.
func (n *Node) syncLinks() {
	for _, peer := range n.pairedPeers(n.ctx) {
		n.startLink(peer).retry()
	}
	n.probeCandidates(n.ctx)
}

// rememberPairingCandidate caches a discovered pairing candidate.
func (n *Node) rememberPairingCandidate(pw *pairingWindow, event pairing.Event) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.pairing != pw || event.Addr == "" {
		return
	}
	if _, ok := pw.candidates[event.Addr]; !ok && len(pw.candidates) >= maxCandidates {
		oldest := ""
		var seen time.Time
		for addr, candidate := range pw.candidates {
			if oldest == "" || candidate.FirstSeen.Before(seen) {
				oldest, seen = addr, candidate.FirstSeen
			}
		}
		delete(pw.candidates, oldest)
	}
	firstSeen := n.clock.Now()
	if known, ok := pw.candidates[event.Addr]; ok {
		firstSeen = known.FirstSeen
	}
	pw.candidates[event.Addr] = PairingCandidate{
		Addr:      event.Addr,
		Endpoint:  pairingEndpoint(event),
		TXT:       event.TXT,
		FirstSeen: firstSeen,
	}
}

// pairingEndpoint maps a pairing candidate event to its live endpoint.
func pairingEndpoint(event pairing.Event) Endpoint {
	switch event.Bearer {
	case pairing.BearerBluetooth:
		return Endpoint{Kind: EndpointBluetooth, Addr: bluetooth.NewAddr(event.Addr)}
	case pairing.BearerRelay:
		return Endpoint{Kind: EndpointRelay}
	default:
		if parsed, err := netip.ParseAddrPort(event.Addr); err == nil {
			return Endpoint{Kind: EndpointUDP, Addr: net.UDPAddrFromAddrPort(parsed)}
		}
		return Endpoint{Kind: EndpointUDP}
	}
}

// listenPairing binds a packet connection for a pairing exchange.
func (n *Node) listenPairing(ctx context.Context) (net.PacketConn, error) {
	return n.cfg.ListenPacket(ctx, 0)
}

// serviceStopper is a discovery that withdraws one announcement.
type serviceStopper interface {
	StopService(service ports.Service) error
}

// pairingDiscovery adapts the injected discovery to the pairing window, which
// withdraws its announcement when it closes.
type pairingDiscovery struct {
	ports.Discovery
}

// StopService withdraws the pairing announcement. A discovery without the call
// keeps the announcement until it stops.
func (d pairingDiscovery) StopService(service ports.Service) error {
	stopper, ok := d.Discovery.(serviceStopper)
	if !ok {
		return nil
	}
	return stopper.StopService(service)
}
