package pairing

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/lebe-dev/unison/core/identity"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/transport"
	"github.com/lebe-dev/unison/internal/observability"
)

// Window and exchange defaults.
const (
	// DefaultWindow is how long a pairing window stays open.
	DefaultWindow = 3 * time.Minute
	// DefaultRequestTimeout bounds one pairing exchange.
	DefaultRequestTimeout = 2 * time.Minute
	// DefaultBluetoothScanTimeout bounds the Bluetooth locator search of a code
	// scan. The discovery burst of a scan is bounded like the discovery burst of
	// a message.
	DefaultBluetoothScanTimeout = 5 * time.Second
	// maxPending bounds the exchanges running at the same time.
	maxPending = 8
	// maxAttempts bounds the pairing connections a window accepts in
	// attemptWindow. Each connection is one try at the short code, so the limit
	// keeps a device from testing codes against the window.
	maxAttempts = 4
	// attemptWindow is the period of the attempt limit.
	attemptWindow = 10 * time.Second
	// eventBuffer is the number of events buffered for the UI.
	eventBuffer = 32
	// locatorSize is the length of the pairing locator.
	locatorSize = 8
	// bluetoothRetryDelay is the pause before a failed Bluetooth scan or
	// accept is retried. A radio that starts later is picked up without
	// reopening the window.
	bluetoothRetryDelay = 2 * time.Second
)

// Errors reported by the pairing window.
var (
	// ErrClosed reports a window that is not open.
	ErrClosed = errors.New("pairing: window is closed")
	// ErrRejected reports a pairing that a user refused.
	ErrRejected = errors.New("pairing: pairing rejected")
	// ErrPeerRevoked reports a device on the deny list.
	ErrPeerRevoked = errors.New("pairing: peer is revoked")
	// ErrRoleMismatch reports a device that proposes another role than the one
	// it is paired with.
	ErrRoleMismatch = errors.New("pairing: role differs from the stored peer")
	// ErrPending reports a device that already has an exchange in progress.
	ErrPending = errors.New("pairing: exchange already in progress")
	// ErrBusy reports a window with too many exchanges in progress.
	ErrBusy = errors.New("pairing: too many exchanges in progress")
	// ErrUnknownRequest reports a device without an exchange in progress.
	ErrUnknownRequest = errors.New("pairing: no exchange with this device")
	// ErrDecided reports a device whose request was already decided.
	ErrDecided = errors.New("pairing: request is already decided")
	// ErrInvalidPeer reports inconsistent identity data of a device.
	ErrInvalidPeer = errors.New("pairing: invalid peer")
	// ErrUnsupported reports a request of a flow that this window does not
	// serve.
	ErrUnsupported = errors.New("pairing: unsupported pairing request")
	// ErrUnreachable reports a device that did not answer on any address: it
	// is turned off, or the network keeps the two devices apart.
	ErrUnreachable = errors.New("pairing: device is not reachable over the network")
	// ErrTooManyAttempts reports a window that received more pairing
	// connections than it accepts in one attempt window.
	ErrTooManyAttempts = errors.New("pairing: too many pairing attempts")
	// ErrBearerUnavailable reports a candidate of a bearer that the window
	// does not have.
	ErrBearerUnavailable = errors.New("pairing: bearer is unavailable")
	// ErrLocator reports a code whose Bluetooth locator no device published.
	ErrLocator = errors.New("pairing: no bluetooth device of the code")
	// ErrIncompatibleVersion reports a peer that speaks another protocol
	// version.
	ErrIncompatibleVersion = errors.New("pairing: incompatible protocol version")
)

// ListenPacketFunc binds a packet connection for the pairing listener and for
// outgoing pairing connections.
type ListenPacketFunc func(ctx context.Context) (net.PacketConn, error)

// Discovery announces and browses pairing instances on the local network.
type Discovery interface {
	Advertise(ctx context.Context, service ports.Service, port int, txt map[string]string) error
	Browse(ctx context.Context, service ports.Service) (<-chan ports.Candidate, error)
	StopService(service ports.Service) error
}

// Options configures a pairing window.
type Options struct {
	// Identity is the local device identity.
	Identity *identity.Identity
	// Trust receives the paired device and the group secrets.
	Trust Store
	// Discovery announces the window and finds the candidates of other ones.
	Discovery Discovery
	// Name is the local device name shown to the other device.
	Name string
	// Platform is the local operating system.
	Platform model.Platform
	// Role is the role proposed to the devices this window pairs with.
	Role model.Role
	// Clock is the time source of the window deadline. The system clock is used
	// when nil.
	Clock ports.Clock
	// Logger receives pairing events. Nothing is logged when nil.
	Logger *slog.Logger
	// ListenPacket binds the packet connections. A UDP socket on a random port
	// is bound when nil.
	ListenPacket ListenPacketFunc
	// Window is how long the window stays open. DefaultWindow is used when
	// zero.
	Window time.Duration
	// RequestTimeout bounds one exchange. DefaultRequestTimeout is used when
	// zero.
	RequestTimeout time.Duration
	// BluetoothScanTimeout bounds the Bluetooth locator search of Scan.
	// DefaultBluetoothScanTimeout is used when zero.
	BluetoothScanTimeout time.Duration
	// Config tunes the QUIC connections of the window.
	Config transport.Config
	// Relay enables pairing discovery and exchanges through the relay when set.
	Relay Relay
	// RelayBeaconInterval is how often the window announces itself on the relay
	// discovery mailbox. One second is used when zero.
	RelayBeaconInterval time.Duration
	// Bluetooth supplies the Bluetooth pairing bearer. The window keeps it on
	// the pairing channel of every link, so the trusted listener and its
	// verifier stay separate. A nil value keeps the window on the local network
	// and the relay only.
	Bluetooth BluetoothBearer
}

// extendRequest asks the timer to restart with a new duration.
type extendRequest struct {
	after time.Duration
	armed chan struct{}
}

// Window is an open pairing window: a pairing listener, its announcement and
// the exchanges in progress. One window serves any number of devices, each one
// confirmed separately. It is safe for concurrent use.
type Window struct {
	opts  Options
	clock ports.Clock
	log   *slog.Logger

	ctx    context.Context
	cancel context.CancelFunc

	listener  *transport.PairingListener
	announced bool
	events    chan Event
	extend    chan extendRequest
	sink      sink
	relayID   [8]byte
	// locator marks the window in the Bluetooth metadata.
	locator [locatorSize]byte
	// emitMu keeps an event send off a closed channel.
	emitMu     sync.RWMutex
	emitClosed bool

	mu       sync.Mutex
	deadline time.Time
	token    Token
	// tokenBusy reports that a scanning device holds the token until its
	// exchange ends.
	tokenBusy bool
	// attempts holds when the window accepted the recent pairing connections.
	attempts []time.Time
	requests map[model.DeviceID]*exchange
	conns    map[*transport.PairingConn]struct{}
	closed   bool

	relayDiscovery      net.PacketConn
	relaySeen           map[[8]byte]struct{}
	relayInvites        map[[8]byte]*relayInvite
	relayDials          map[[8]byte]struct{}
	relayReady          map[[8]byte]chan struct{}
	relayInviteAttempts []time.Time
	lastRelayBeacon     time.Time

	wg        sync.WaitGroup
	closeOnce sync.Once
	closedCh  chan struct{}
}

// sink receives the events of a window that has no event channel. The scanning
// device uses it, because its exchange is not bound to a window of its own.
type sink func(Event)

// Open opens a pairing window: it binds the pairing listener and announces it on
// the local network. The listener and the announcement live until Close or the
// window timeout.
func Open(ctx context.Context, opts Options) (*Window, error) {
	switch {
	case opts.Identity == nil:
		return nil, errors.New("pairing: nil identity")
	case opts.Trust == nil:
		return nil, errors.New("pairing: nil trust store")
	case opts.Discovery == nil:
		return nil, errors.New("pairing: nil discovery")
	case opts.Name == "":
		return nil, errors.New("pairing: empty device name")
	case opts.Role != model.RolePersonal && opts.Role != model.RoleFriends:
		return nil, fmt.Errorf("pairing: role %s cannot be proposed", opts.Role)
	}
	if opts.Clock == nil {
		opts.Clock = ports.SystemClock
	}
	if opts.ListenPacket == nil {
		opts.ListenPacket = listenUDP
	}
	if opts.Window <= 0 {
		opts.Window = DefaultWindow
	}
	if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = DefaultRequestTimeout
	}

	relayID, err := newRelayID()
	if err != nil {
		return nil, err
	}
	w := &Window{
		opts:         opts,
		clock:        opts.Clock,
		log:          opts.Logger,
		events:       make(chan Event, eventBuffer),
		extend:       make(chan extendRequest, 1),
		relayID:      relayID,
		requests:     make(map[model.DeviceID]*exchange),
		conns:        make(map[*transport.PairingConn]struct{}),
		relaySeen:    make(map[[8]byte]struct{}),
		relayInvites: make(map[[8]byte]*relayInvite),
		relayDials:   make(map[[8]byte]struct{}),
		relayReady:   make(map[[8]byte]chan struct{}),
		closedCh:     make(chan struct{}),
	}
	token, err := NewToken()
	if err != nil {
		return nil, err
	}
	w.token = token
	locator, err := newLocator()
	if err != nil {
		return nil, err
	}
	w.locator = locator
	w.ctx, w.cancel = context.WithCancel(ctx)
	w.deadline = w.clock.Now().Add(opts.Window)

	if err := w.bind(); err != nil {
		w.cancel()
		return nil, err
	}
	if err := w.announce(); err != nil {
		w.closeListener()
		w.cancel()
		return nil, err
	}

	w.wg.Add(2)
	if w.listener != nil {
		w.wg.Add(1)
		go w.runAccept()
	}
	if opts.Bluetooth != nil {
		w.wg.Add(2)
		go w.runBluetoothAccept()
		go w.runBluetoothBrowse()
	}
	go w.runBrowse()
	go w.runTimer()
	if opts.Relay != nil {
		w.wg.Add(1)
		go w.runRelayDiscovery()
	}
	return w, nil
}

// bind opens the local network listener. A failure is fatal only when the
// window has no Bluetooth bearer to fall back to.
func (w *Window) bind() error {
	var udpErr error
	pc, err := w.opts.ListenPacket(w.ctx)
	if err != nil {
		udpErr = fmt.Errorf("pairing: listen: %w", err)
	} else {
		listener, lerr := transport.NewPairingListener(pc, w.opts.Identity, transport.AcceptPairingPeer, w.opts.Config)
		if lerr != nil {
			_ = pc.Close()
			udpErr = lerr
		} else {
			w.listener = listener
		}
	}
	if w.listener == nil && w.opts.Bluetooth == nil {
		if udpErr == nil {
			udpErr = ErrBearerUnavailable
		}
		return udpErr
	}
	if udpErr != nil && w.log != nil {
		w.log.Debug("pairing window has no local network listener", "error", udpErr)
	}
	return nil
}

// closeListener closes the local network listener.
func (w *Window) closeListener() {
	if w.listener != nil {
		_ = w.listener.Close()
	}
}

// Role returns the role the window proposes to the devices it initiates
// pairing with.
func (w *Window) Role() model.Role {
	return w.opts.Role
}

// Addr returns the address of the pairing listener. It is nil when the window
// runs on Bluetooth only.
func (w *Window) Addr() net.Addr {
	if w.listener == nil {
		return nil
	}
	return w.listener.Addr()
}

// Port returns the port of the pairing listener, or zero when the window runs
// on Bluetooth only.
func (w *Window) Port() int {
	return portOf(w.Addr())
}

// Locator returns the random locator of the window and whether the window is
// still open. The locator marks the window in the Bluetooth metadata; it is
// regenerated for every window and is not an identity.
func (w *Window) Locator() ([locatorSize]byte, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return [locatorSize]byte{}, false
	}
	return w.locator, true
}

// newLocator returns a random non-zero pairing locator.
func newLocator() ([locatorSize]byte, error) {
	for {
		var locator [locatorSize]byte
		if _, err := rand.Read(locator[:]); err != nil {
			return locator, err
		}
		if locator != [locatorSize]byte{} {
			return locator, nil
		}
	}
}

// QR returns the pairing code of the window. A scanning device connects to one
// of the addresses of the code, so addrs are the addresses of the pairing
// listener that the scanning device can reach. When none are given, a listener
// bound to a specific address is used as is, and a listener bound to a wildcard
// address is replaced by the addresses of the local interfaces. A window that
// runs on Bluetooth adds the locator it publishes in its metadata, so the code
// works without an address. The code holds a token of the window, so it must
// not be logged or stored.
func (w *Window) QR(addrs ...string) (QR, error) {
	w.mu.Lock()
	closed, token := w.closed, w.token
	w.mu.Unlock()
	if closed {
		return QR{}, ErrClosed
	}

	code := QR{
		DeviceID:    w.opts.Identity.DeviceID(),
		Fingerprint: w.opts.Identity.CertFingerprint(),
		Token:       token,
		Role:        w.opts.Role,
	}
	if w.opts.Bluetooth != nil {
		code.Locator = slices.Clone(w.locator[:])
	}
	codeAddrs, err := w.codeAddrs(addrs)
	if err != nil {
		return QR{}, err
	}
	code.Addrs = codeAddrs
	if _, err := code.URI(); err != nil {
		return QR{}, err
	}
	return code, nil
}

// codeAddrs returns the addresses to put into the pairing code. A window that
// also runs on Bluetooth may have none.
func (w *Window) codeAddrs(addrs []string) ([]string, error) {
	if len(addrs) > 0 {
		return addrs, nil
	}
	bluetooth := w.opts.Bluetooth != nil
	if addr := w.Addr(); addr != nil {
		if parsed, err := netip.ParseAddrPort(addr.String()); err == nil && !parsed.Addr().IsUnspecified() {
			return []string{parsed.String()}, nil
		}
		local, err := LocalAddresses(w.Port())
		if err != nil {
			if bluetooth {
				return nil, nil
			}
			return nil, err
		}
		return local, nil
	}
	if bluetooth {
		return nil, nil
	}
	return nil, ErrBearerUnavailable
}

// claimToken takes the token for one exchange. It reports whether token is the
// current one and no other exchange holds it.
func (w *Window) claimToken(token []byte) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.tokenBusy || !w.token.tokenMatches(token) {
		return false
	}
	w.tokenBusy = true
	return true
}

// releaseToken gives the token back after a failed exchange, or replaces it
// after a completed one.
func (w *Window) releaseToken(used Token, paired bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !paired {
		// Another window opening replaced the token meanwhile; the one of this
		// exchange is gone with it.
		if w.token == used {
			w.tokenBusy = false
		}
		return
	}
	token, err := NewToken()
	if err != nil {
		// Without a fresh token the window stays usable for the SAS flow only.
		w.token = Token{}
		w.tokenBusy = false
		return
	}
	w.token = token
	w.tokenBusy = false
}

// Deadline returns when the window closes unless it is extended.
func (w *Window) Deadline() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.deadline
}

// Events returns the stream of pairing events. The channel is closed when the
// window closes.
func (w *Window) Events() <-chan Event {
	return w.events
}

// Done returns a channel that is closed when the window closes.
func (w *Window) Done() <-chan struct{} {
	return w.closedCh
}

// Extend restarts the auto-close timer.
func (w *Window) Extend() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return ErrClosed
	}
	w.deadline = w.clock.Now().Add(w.opts.Window)
	w.mu.Unlock()

	armed := make(chan struct{})
	select {
	case w.extend <- extendRequest{after: w.opts.Window, armed: armed}:
	case <-w.ctx.Done():
		return ErrClosed
	}
	select {
	case <-armed:
		return nil
	case <-w.ctx.Done():
		return ErrClosed
	}
}

// Confirm accepts the request of the device. The pairing completes when the
// other device accepts as well. Repeating the same decision is a no-op.
func (w *Window) Confirm(ctx context.Context, id model.DeviceID) error {
	return w.decideLocal(ctx, id, true)
}

// Reject refuses the request of the device. Nothing is written to the trust
// store on either device.
func (w *Window) Reject(ctx context.Context, id model.DeviceID) error {
	return w.decideLocal(ctx, id, false)
}

// Dial starts a pairing exchange with the candidate at addr and blocks until
// the devices are paired, the exchange is refused or ctx ends. Events report
// the SAS to show and the outcome.
func (w *Window) Dial(ctx context.Context, addr string) error {
	if addr == "" {
		return errors.New("pairing: empty address")
	}
	candidate := Candidate{Bearer: BearerUDP, Addr: addr}
	if _, ok := ParseRelayAddr(addr); ok {
		candidate.Bearer = BearerRelay
	}
	return w.DialCandidate(ctx, candidate)
}

// DialCandidate starts a pairing exchange with the candidate and blocks until
// the devices are paired, the exchange is refused or ctx ends. The candidate
// names the bearer the device was found on, so the same short-code flow runs on
// the local network, the relay and Bluetooth.
func (w *Window) DialCandidate(ctx context.Context, candidate Candidate) error {
	if candidate.Addr == "" {
		return errors.New("pairing: empty address")
	}
	switch candidate.Bearer {
	case BearerBluetooth:
		return w.dialBluetooth(ctx, candidate)
	case BearerRelay:
		targetID, ok := ParseRelayAddr(candidate.Addr)
		if !ok {
			return fmt.Errorf("pairing: address %q is not a relay address", candidate.Addr)
		}
		return w.dialRelay(ctx, targetID)
	default:
		return w.dialUDP(ctx, candidate.Addr)
	}
}

// dialUDP starts a pairing exchange with a local network address.
func (w *Window) dialUDP(ctx context.Context, addr string) error {
	target, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return fmt.Errorf("pairing: address %q: %w", addr, err)
	}
	if w.isClosed() {
		return ErrClosed
	}

	fl := flow{method: MethodSAS}
	conn, dialer, err := w.connect(ctx, func(dialer *transport.Dialer) (*transport.PairingConn, error) {
		conn, err := dialer.DialPairing(ctx, target, identity.CertFingerprint{})
		if err != nil {
			return nil, unreachableError(err)
		}
		return conn, nil
	})
	if err != nil {
		w.reportFailure(peerInfo{}, fl, err)
		return err
	}
	defer func() { _ = dialer.Close() }()
	defer w.untrack(conn)
	defer func() { _ = conn.Close() }()

	return w.run(ctx, conn, true, fl)
}

// dialBluetooth starts a pairing exchange on the pairing channel of a
// Bluetooth link.
func (w *Window) dialBluetooth(ctx context.Context, candidate Candidate) error {
	fl := flow{method: MethodSAS}
	sc, err := w.dialBluetoothConn(ctx, candidate, identity.CertFingerprint{})
	if err != nil {
		w.reportFailure(peerInfo{}, fl, err)
		return err
	}
	defer sc.Close()
	if err := w.track(sc.conn); err != nil {
		return err
	}
	defer w.untrack(sc.conn)

	return w.run(ctx, sc.conn, true, fl)
}

// dialBluetoothConn opens a pairing connection on the pairing channel of a
// Bluetooth link. A non-zero pin requires the certificate of the peer to match
// it, so a code binds the identity of the showing device on Bluetooth as well.
func (w *Window) dialBluetoothConn(ctx context.Context, candidate Candidate, pin identity.CertFingerprint) (*scanConn, error) {
	if w.opts.Bluetooth == nil {
		return nil, ErrBearerUnavailable
	}
	if w.isClosed() {
		return nil, ErrClosed
	}

	bc, err := w.opts.Bluetooth.Dial(ctx, candidate)
	if err != nil {
		return nil, unreachableError(err)
	}
	if bc.PacketConn == nil {
		if bc.Close != nil {
			bc.Close()
		}
		return nil, errors.New("pairing: bluetooth dialer without a packet connection")
	}
	dialer, err := transport.NewDialer(bc.PacketConn, w.opts.Identity, unpairedVerifier{}, w.opts.Config)
	if err != nil {
		if bc.Close != nil {
			bc.Close()
		}
		return nil, err
	}

	conn, err := dialer.DialPairing(ctx, bc.PacketConn.LocalAddr(), pin)
	if err != nil {
		_ = dialer.Close()
		return nil, unreachableError(err)
	}
	return &scanConn{conn: conn, dialer: dialer, release: bc.Close}, nil
}

// connect opens a dialer and a tracked pairing connection with dial. The
// caller closes the connection and the dialer.
func (w *Window) connect(ctx context.Context, dial func(*transport.Dialer) (*transport.PairingConn, error)) (*transport.PairingConn, *transport.Dialer, error) {
	pc, err := w.opts.ListenPacket(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("pairing: listen: %w", err)
	}
	// The dialer owns the packet connection and closes it.
	dialer, err := transport.NewDialer(pc, w.opts.Identity, unpairedVerifier{}, w.opts.Config)
	if err != nil {
		_ = pc.Close()
		return nil, nil, err
	}

	conn, err := dial(dialer)
	if err != nil {
		_ = dialer.Close()
		return nil, nil, err
	}
	if err := w.track(conn); err != nil {
		_ = conn.Close()
		_ = dialer.Close()
		return nil, nil, err
	}
	return conn, dialer, nil
}

// unreachableError marks a dial failure of a device that did not answer.
func unreachableError(err error) error {
	if transport.IsUnreachable(err) {
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	return err
}

// Close stops the listener, withdraws the announcement and drops every exchange
// in progress without writing to the trust store. It blocks until the window is
// fully closed.
func (w *Window) Close() error {
	w.closeOnce.Do(w.teardown)
	<-w.closedCh
	return nil
}

// teardown releases the resources of the window. It is called once.
func (w *Window) teardown() {
	w.mu.Lock()
	w.closed = true
	conns := make([]*transport.PairingConn, 0, len(w.conns))
	for conn := range w.conns {
		conns = append(conns, conn)
	}
	pending := len(w.requests)
	w.mu.Unlock()

	w.cancel()
	if w.announced {
		if err := w.opts.Discovery.StopService(ports.ServicePairing); err != nil && w.log != nil {
			w.log.Warn("pairing announcement not withdrawn", "error", err)
		}
	}
	// Close the connections before the listener: the listener owns the packet
	// connection, and a connection can only notify its peer while it can still
	// send.
	for _, conn := range conns {
		_ = conn.Close()
	}
	w.closeListener()
	w.wg.Wait()

	if w.log != nil && pending > 0 {
		w.log.Info("pairing window closed with pending requests", "pending", pending)
	}
	w.emitMu.Lock()
	w.emitClosed = true
	select {
	case w.events <- Event{Kind: EventClosed}:
	default:
	}
	close(w.events)
	w.emitMu.Unlock()
	close(w.closedCh)
}

// announce publishes the pairing listener on the local network. A window
// without a local network listener has nothing to announce.
func (w *Window) announce() error {
	if w.listener == nil {
		return nil
	}
	port := w.Port()
	if port == 0 {
		return errors.New("pairing: listener without a port")
	}
	if err := w.opts.Discovery.Advertise(w.ctx, ports.ServicePairing, port, nil); err != nil {
		return fmt.Errorf("pairing: announce: %w", err)
	}
	w.announced = true
	return nil
}

// runAccept accepts pairing connections until the window closes. A connection
// that fails the handshake does not stop the window.
func (w *Window) runAccept() {
	defer w.wg.Done()
	defer observability.Recover()
	for {
		conn, err := w.listener.Accept(w.ctx)
		if err != nil {
			if w.isClosed() || w.ctx.Err() != nil {
				return
			}
			if w.log != nil {
				w.log.Warn("pairing connection refused", "error", err)
			}
			continue
		}
		if err := w.trackAccepted(conn); err != nil {
			if w.log != nil && !errors.Is(err, ErrClosed) {
				w.log.Warn("pairing connection dropped", "error", err)
			}
			_ = conn.Close()
			continue
		}
		go func() {
			defer w.untrack(conn)
			defer func() { _ = conn.Close() }()
			defer observability.Recover()
			_ = w.run(w.ctx, conn, false, flow{method: MethodSAS})
		}()
	}
}

// runBluetoothAccept serves the pairing channels of incoming Bluetooth links.
// Every channel gets its own pairing listener, so a pairing connection never
// shares a listener with the trusted one.
func (w *Window) runBluetoothAccept() {
	defer w.wg.Done()
	defer observability.Recover()
	for {
		bc, err := w.opts.Bluetooth.Accept(w.ctx)
		if err != nil {
			if w.ctx.Err() != nil {
				return
			}
			if w.log != nil {
				w.log.Debug("bluetooth pairing listener stopped", "error", err)
			}
			if !w.waitBluetoothRetry() {
				return
			}
			continue
		}
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.serveBluetoothConn(bc)
		}()
	}
}

// serveBluetoothConn accepts one pairing connection on the pairing channel of a
// link and runs one exchange. The link is released with the connection.
func (w *Window) serveBluetoothConn(bc BluetoothConn) {
	defer observability.Recover()
	if bc.Close != nil {
		defer bc.Close()
	}
	if bc.PacketConn == nil {
		return
	}
	listener, err := transport.NewPairingListener(bc.PacketConn, w.opts.Identity, transport.AcceptPairingPeer, w.opts.Config)
	if err != nil {
		if w.log != nil {
			w.log.Debug("opening a bluetooth pairing listener failed", "error", err)
		}
		return
	}
	defer func() { _ = listener.Close() }()

	ctx, cancel := context.WithTimeout(w.ctx, w.handshakeTimeout())
	conn, err := listener.Accept(ctx)
	cancel()
	if err != nil {
		return
	}
	if err := w.trackAccepted(conn); err != nil {
		if w.log != nil && !errors.Is(err, ErrClosed) {
			w.log.Debug("pairing connection dropped", "error", err)
		}
		_ = conn.Close()
		return
	}
	defer w.untrack(conn)
	defer func() { _ = conn.Close() }()

	_ = w.run(w.ctx, conn, false, flow{method: MethodSAS})
}

// runBluetoothBrowse reports the Bluetooth pairing candidates. A scan that stops
// because the radio is unavailable is retried, so a radio that starts later
// still reaches the window.
func (w *Window) runBluetoothBrowse() {
	defer w.wg.Done()
	defer observability.Recover()
	for {
		if w.ctx.Err() != nil {
			return
		}
		candidates, err := w.opts.Bluetooth.Scan(w.ctx)
		if err != nil {
			if w.log != nil && w.ctx.Err() == nil {
				w.log.Debug("bluetooth pairing scan failed", "error", err)
			}
			if !w.waitBluetoothRetry() {
				return
			}
			continue
		}
		if !w.forwardBluetoothCandidates(candidates) {
			return
		}
		if !w.waitBluetoothRetry() {
			return
		}
	}
}

// forwardBluetoothCandidates reports the candidates of one scan until the scan
// ends. It reports false when the window closed.
func (w *Window) forwardBluetoothCandidates(candidates <-chan Candidate) bool {
	for {
		select {
		case <-w.ctx.Done():
			return false
		case candidate, ok := <-candidates:
			if !ok {
				return true
			}
			w.emit(Event{
				Kind:   EventCandidate,
				Bearer: BearerBluetooth,
				Addr:   candidate.Addr,
				TXT:    candidate.TXT,
			})
		}
	}
}

// waitBluetoothRetry pauses before a failed Bluetooth call is retried. It
// reports false when the window closed meanwhile.
func (w *Window) waitBluetoothRetry() bool {
	timer := time.NewTimer(bluetoothRetryDelay)
	defer timer.Stop()
	select {
	case <-w.ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// handshakeTimeout bounds one pairing handshake on a bearer.
func (w *Window) handshakeTimeout() time.Duration {
	if w.opts.Config.HandshakeTimeout > 0 {
		return w.opts.Config.HandshakeTimeout
	}
	return transport.HandshakeTimeout
}

// runBrowse reports the pairing candidates found on the local network.
func (w *Window) runBrowse() {
	defer w.wg.Done()
	defer observability.Recover()
	candidates, err := w.opts.Discovery.Browse(w.ctx, ports.ServicePairing)
	if err != nil {
		if w.log != nil && w.ctx.Err() == nil {
			w.log.Warn("pairing browse failed", "error", err)
		}
		return
	}
	for {
		select {
		case <-w.ctx.Done():
			return
		case candidate, ok := <-candidates:
			if !ok {
				return
			}
			w.emit(Event{Kind: EventCandidate, Bearer: BearerUDP, Addr: candidate.Addr, TXT: candidate.TXT})
		}
	}
}

// runTimer closes the window when its time is over or when the context of the
// window ends.
func (w *Window) runTimer() {
	defer w.wg.Done()
	defer observability.Recover()
	timer := w.clock.After(w.opts.Window)
	for {
		select {
		case <-w.ctx.Done():
			if !w.isClosed() {
				go func() {
					defer observability.Recover()
					_ = w.Close()
				}()
			}
			return
		case request := <-w.extend:
			timer = w.clock.After(request.after)
			close(request.armed)
		case <-timer:
			go func() {
				defer observability.Recover()
				_ = w.Close()
			}()
			return
		}
	}
}

// track registers an exchange connection.
func (w *Window) track(conn *transport.PairingConn) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.trackLocked(conn)
}

// trackAccepted registers a connection that a device dialed, after counting the
// attempt. A device that tests the short code needs one connection per try, so
// a window refuses more than maxAttempts of them in attemptWindow.
func (w *Window) trackAccepted(conn *transport.PairingConn) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.recentAttemptsLocked() >= maxAttempts {
		return ErrTooManyAttempts
	}
	w.attempts = append(w.attempts, w.clock.Now())
	return w.trackLocked(conn)
}

// recentAttemptsLocked prunes expired attempt timestamps and returns the count
// within attemptWindow. The caller must hold mu.
func (w *Window) recentAttemptsLocked() int {
	now := w.clock.Now()
	recent := w.attempts[:0]
	for _, at := range w.attempts {
		if now.Sub(at) < attemptWindow {
			recent = append(recent, at)
		}
	}
	w.attempts = recent
	return len(w.attempts)
}

// trackLocked registers a connection with mu held.
func (w *Window) trackLocked(conn *transport.PairingConn) error {
	if w.closed {
		return ErrClosed
	}
	if len(w.conns) >= maxPending {
		return ErrBusy
	}
	w.conns[conn] = struct{}{}
	w.wg.Add(1)
	return nil
}

// untrack unregisters an exchange connection.
func (w *Window) untrack(conn *transport.PairingConn) {
	w.mu.Lock()
	delete(w.conns, conn)
	w.mu.Unlock()
	w.wg.Done()
}

// isClosed reports whether the window is closed.
func (w *Window) isClosed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

// emit delivers an event to the UI.
func (w *Window) emit(ev Event) {
	if w.sink != nil {
		w.sink(ev)
		return
	}
	w.emitMu.RLock()
	defer w.emitMu.RUnlock()
	if w.emitClosed {
		return
	}
	select {
	case w.events <- ev:
	case <-w.ctx.Done():
	}
}

// decideLocal records the decision of the local user on the request of a
// device.
func (w *Window) decideLocal(ctx context.Context, id model.DeviceID, accepted bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	w.mu.Lock()
	ex, ok := w.requests[id]
	w.mu.Unlock()
	if !ok {
		return ErrUnknownRequest
	}
	return ex.decide(accepted)
}

// listenUDP binds a UDP socket on a random port.
func listenUDP(context.Context) (net.PacketConn, error) {
	return net.ListenPacket("udp", ":0")
}

// portOf returns the port of addr, or zero when addr has none.
func portOf(addr net.Addr) int {
	if addr == nil {
		return 0
	}
	_, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return 0
	}
	p, err := strconv.Atoi(port)
	if err != nil {
		return 0
	}
	return p
}

// unpairedVerifier is the dialer verifier of a pairing connection. The dialer
// never asks it: a pairing peer is authenticated by the SAS flow, not by the
// trust store.
type unpairedVerifier struct{}

// VerifyPeer reports that the verifier is not used.
func (unpairedVerifier) VerifyPeer(context.Context, *x509.Certificate) (transport.Peer, error) {
	return transport.Peer{}, errors.New("pairing: the pairing dialer does not verify peers")
}
