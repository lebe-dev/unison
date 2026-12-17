package pairing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"

	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/transport"
)

// maxLocatorAttempts bounds the Bluetooth devices one scan connects to while it
// looks for the locator of the code.
const maxLocatorAttempts = 4

// Scan pairs this device with the device of a pairing code. The scanning device
// connects to an address of the code or to the Bluetooth device that publishes
// the locator of the code, accepts only the certificate the code pins, and
// sends the token with a signed request. The showing device asks its user to
// confirm the pair; the scanning device accepted it by reading the code.
//
// Only the identity, trust store, name, platform, clock, logger, request
// timeout, Bluetooth scan timeout and transport settings of opts are used, and
// the role of the code replaces opts.Role. The exchange runs without a window of
// its own, so nothing is announced on the local network. onEvent receives the
// events of the exchange and may be nil.
func Scan(ctx context.Context, opts Options, uri string, onEvent func(Event)) error {
	code, err := ParseQR(uri)
	if err != nil {
		return err
	}
	switch {
	case opts.Identity == nil:
		return errors.New("pairing: nil identity")
	case opts.Trust == nil:
		return errors.New("pairing: nil trust store")
	case opts.Name == "":
		return errors.New("pairing: empty device name")
	}
	opts.Role = code.Role
	if opts.Clock == nil {
		opts.Clock = ports.SystemClock
	}
	if opts.ListenPacket == nil {
		opts.ListenPacket = listenUDP
	}
	if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = DefaultRequestTimeout
	}

	w := &Window{
		opts:     opts,
		clock:    opts.Clock,
		log:      opts.Logger,
		requests: make(map[model.DeviceID]*exchange),
		conns:    make(map[*transport.PairingConn]struct{}),
		closedCh: make(chan struct{}),
	}
	if onEvent != nil {
		w.sink = onEvent
	}
	w.ctx, w.cancel = context.WithCancel(ctx)
	defer w.closeScan()

	return w.scan(w.ctx, code)
}

// scan connects to the device of the code and runs one exchange. A failure to
// reach the device is reported like a failed exchange, so the screen that waits
// for the result learns about it.
func (w *Window) scan(ctx context.Context, code QR) error {
	fl := flow{
		method: MethodQR,
		token:  code.Token,
		pin:    code.Fingerprint,
		id:     code.DeviceID,
	}
	sc, err := w.connectCode(ctx, code)
	if err != nil {
		w.reportFailure(peerInfo{id: code.DeviceID}, fl, err)
		return err
	}
	defer sc.Close()

	if err := w.track(sc.conn); err != nil {
		return err
	}
	defer w.untrack(sc.conn)

	return w.run(ctx, sc.conn, true, fl)
}

// scanConn is a pairing connection a scan opened, with the resources it owns.
type scanConn struct {
	// conn is the pairing connection.
	conn *transport.PairingConn
	// dialer owns the local packet connection of a local network attempt.
	dialer *transport.Dialer
	// release closes the Bluetooth link of a Bluetooth attempt.
	release func()
}

// Close closes the connection and the resources it owns.
func (c *scanConn) Close() {
	if c.conn != nil {
		_ = c.conn.Close()
	}
	if c.dialer != nil {
		_ = c.dialer.Close()
	}
	if c.release != nil {
		c.release()
	}
}

// scanAttempt is the result of one route of a code scan.
type scanAttempt struct {
	conn *scanConn
	err  error
}

// connectCode races the addresses of the code and its Bluetooth locator. The
// first route that passes the pinned certificate check wins, and the others are
// cancelled.
func (w *Window) connectCode(ctx context.Context, code QR) (*scanConn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make(chan scanAttempt, 2)
	routes := 0
	if len(code.Addrs) > 0 {
		routes++
		go func() { results <- w.dialAddrs(ctx, code) }()
	}
	if len(code.Locator) > 0 && w.opts.Bluetooth != nil {
		routes++
		go func() { results <- w.dialLocator(ctx, code) }()
	}
	if routes == 0 {
		return nil, fmt.Errorf("%w: the code has no route", ErrBearerUnavailable)
	}

	failures := make([]error, 0, routes)
	for i := 0; i < routes; i++ {
		attempt := <-results
		if attempt.conn != nil {
			cancel()
			drainScanAttempts(results, routes-i-1)
			return attempt.conn, nil
		}
		failures = append(failures, attempt.err)
	}
	return nil, routeFailure(failures)
}

// drainScanAttempts closes the connections of the routes that lost the race.
func drainScanAttempts(results <-chan scanAttempt, remaining int) {
	go func() {
		for i := 0; i < remaining; i++ {
			if attempt := <-results; attempt.conn != nil {
				attempt.conn.Close()
			}
		}
	}()
}

// routeFailure joins the failures of every route of a code. A code whose routes
// only did not answer reports that the device is unreachable.
func routeFailure(failures []error) error {
	joined := errors.Join(failures...)
	unreachable := len(failures) > 0
	for _, err := range failures {
		if err == nil || transport.IsUnreachable(err) || errors.Is(err, ErrUnreachable) || errors.Is(err, ErrLocator) {
			continue
		}
		unreachable = false
	}
	if unreachable {
		return fmt.Errorf("%w: no route of the code answered: %w", ErrUnreachable, joined)
	}
	return fmt.Errorf("pairing: connect to the device of the code: %w", joined)
}

// dialAddrs tries the addresses of the code one after another. The addresses of
// one device lead to the same window, so they are not raced against each other.
func (w *Window) dialAddrs(ctx context.Context, code QR) scanAttempt {
	timeout := w.opts.Config.HandshakeTimeout
	if timeout <= 0 {
		timeout = transport.HandshakeTimeout
	}

	var failures []error
	for _, addr := range code.Addrs {
		target, err := net.ResolveUDPAddr("udp", addr)
		if err != nil {
			failures = append(failures, fmt.Errorf("pairing: address %q: %w", addr, err))
			continue
		}
		attempt, cancel := context.WithTimeout(ctx, timeout)
		conn, dialer, err := w.connect(attempt, func(dialer *transport.Dialer) (*transport.PairingConn, error) {
			return dialer.DialPairing(attempt, target, code.Fingerprint)
		})
		cancel()
		if err == nil {
			return scanAttempt{conn: &scanConn{conn: conn, dialer: dialer}}
		}
		failures = append(failures, err)
		if ctx.Err() != nil {
			break
		}
	}
	joined := errors.Join(failures...)
	if len(failures) > 0 && !slices.ContainsFunc(failures, func(err error) bool { return !transport.IsUnreachable(err) }) {
		return scanAttempt{err: fmt.Errorf("%w: no address of the code answered: %w", ErrUnreachable, joined)}
	}
	return scanAttempt{err: joined}
}

// dialLocator looks for the Bluetooth device that publishes the locator of the
// code and connects to it. A device that publishes the locator without the
// pinned certificate is skipped, and the search stops at the scan timeout.
func (w *Window) dialLocator(ctx context.Context, code QR) scanAttempt {
	if w.opts.Bluetooth == nil {
		return scanAttempt{err: ErrBearerUnavailable}
	}
	timeout := w.opts.BluetoothScanTimeout
	if timeout <= 0 {
		timeout = DefaultBluetoothScanTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	candidates, err := w.opts.Bluetooth.Scan(ctx)
	if err != nil {
		return scanAttempt{err: err}
	}
	var failures []error
	for attempts := 0; attempts < maxLocatorAttempts; {
		select {
		case <-ctx.Done():
			return scanAttempt{err: errors.Join(append(failures, ErrLocator)...)}
		case candidate, ok := <-candidates:
			if !ok {
				if len(failures) > 0 {
					return scanAttempt{err: errors.Join(failures...)}
				}
				return scanAttempt{err: ErrLocator}
			}
			if !bytes.Equal(candidate.Locator, code.Locator) {
				continue
			}
			attempts++
			conn, err := w.dialBluetoothConn(ctx, candidate, code.Fingerprint)
			if err == nil {
				return scanAttempt{conn: conn}
			}
			failures = append(failures, err)
		}
	}
	return scanAttempt{err: errors.Join(append(failures, ErrLocator)...)}
}

// closeScan releases a window that has no listener or announcement.
func (w *Window) closeScan() {
	w.mu.Lock()
	already := w.closed
	w.closed = true
	w.mu.Unlock()
	if already {
		return
	}
	w.cancel()
	close(w.closedCh)
}
