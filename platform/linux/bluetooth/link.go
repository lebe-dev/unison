package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// GATT methods and options of the data plane.
const (
	gattMethodWriteValue    = bluezGattCharacteristic + ".WriteValue"
	gattMethodStartNotify   = bluezGattCharacteristic + ".StartNotify"
	gattMethodStopNotify    = bluezGattCharacteristic + ".StopNotify"
	gattMethodAcquireWrite  = bluezGattCharacteristic + ".AcquireWrite"
	gattMethodAcquireNotify = bluezGattCharacteristic + ".AcquireNotify"

	gattKeyType      = "type"
	gattWriteCommand = "command"
	gattWriteRequest = "request"

	// writeSlice bounds one write to an acquired characteristic.
	writeSlice = 500 * time.Millisecond
)

// linkMatchRules subscribe the data plane of one connected device. The queue of
// a closed link is removed, so a late signal of an old generation has no reader.
var linkMatchRules = []string{
	"type='signal',sender='org.bluez',interface='org.freedesktop.DBus.Properties',member='PropertiesChanged'",
	"type='signal',sender='org.bluez',interface='org.freedesktop.DBus.ObjectManager',member='InterfacesRemoved'",
	"type='signal',sender='org.freedesktop.DBus',interface='org.freedesktop.DBus',member='NameOwnerChanged',path='/org/freedesktop/DBus',arg0='org.bluez'",
}

// centralBearer is the data plane of one connected device generation. It turns
// downlink values into inbound fragments and uplink writes into outbound ones.
//
// A new connection creates a new link, so a late signal of a closed link has no
// queue left to reach. The central reports its ATT payload on the control
// characteristic before the first fragment, so the peripheral sends fragments
// the central can parse.
type centralBearer struct {
	bus       Bus
	peer      *Peer
	log       *slog.Logger
	fragments *fragmentLink

	queue *signalQueue

	mtu int
	// write and notify are the acquired characteristics of the optional fast
	// path. A nil connection means the stable method path serves that
	// direction.
	write    net.Conn
	notify   net.Conn
	downlink bool
	control  bool

	loopDone  chan struct{}
	fileDone  chan struct{}
	closeOnce sync.Once
}

// centralBearer implements the platform link.
var _ platformbluetooth.Link = (*centralBearer)(nil)

// openCentralLink negotiates the payload of a connected device and starts its
// data plane.
func openCentralLink(ctx context.Context, bus Bus, peer *Peer, log *slog.Logger) (*centralBearer, error) {
	if bus == nil || peer == nil {
		return nil, corebt.ErrLinkLost
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	link := &centralBearer{
		bus:      bus,
		peer:     peer,
		log:      log,
		loopDone: make(chan struct{}),
		fileDone: make(chan struct{}),
		mtu:      defaultPayload,
	}
	link.fragments = newFragmentLink(link.release)
	link.queue = newSignalQueue(bus, nil)
	for _, rule := range linkMatchRules {
		if err := link.queue.addMatch(rule); err != nil {
			link.queue.close()
			return nil, fmt.Errorf("%w: %w", corebt.ErrLinkLost, centralFailure(err))
		}
	}

	if err := link.negotiate(ctx); err != nil {
		link.fragments.fail(err)
		return nil, err
	}
	go link.loop()
	if link.notify != nil {
		go link.readAcquired()
	}
	return link, nil
}

// negotiate takes the optional fast paths, subscribes the downlink and reports
// the ATT payload of the link to the peer.
func (l *centralBearer) negotiate(ctx context.Context) error {
	payload := defaultPayload
	if file, att, err := acquireCharacteristic(ctx, l.bus, l.peer.chars.uplink, gattMethodAcquireWrite); err == nil {
		l.write = file
		payload = reportPayload(att)
	} else {
		l.log.Debug("bluetooth write acquisition is not available", "error", err)
	}
	if file, att, err := acquireCharacteristic(ctx, l.bus, l.peer.chars.downlink, gattMethodAcquireNotify); err == nil {
		l.notify = file
		if value := reportPayload(att); value < payload {
			payload = value
		}
	} else {
		l.log.Debug("bluetooth notify acquisition is not available", "error", err)
	}
	if err := l.subscribe(ctx); err != nil {
		return err
	}
	l.mtu = payload
	return l.sendReport(ctx)
}

// subscribe starts the notifications of the downlink and the control
// characteristic. An acquired downlink receives its values from the file
// instead.
func (l *centralBearer) subscribe(ctx context.Context) error {
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if l.notify == nil {
		if err := startNotify(callCtx, l.bus, l.peer.chars.downlink); err != nil {
			return err
		}
		l.downlink = true
	}
	if err := startNotify(callCtx, l.bus, l.peer.chars.control); err != nil {
		return err
	}
	l.control = true
	return nil
}

// sendReport writes the ATT payload to the control characteristic. A peripheral
// that never receives the report serves the link at the default payload.
func (l *centralBearer) sendReport(ctx context.Context) error {
	raw, err := encodeReport(l.mtu)
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	err = l.bus.Object(serviceName, l.peer.chars.control).CallWithContext(
		callCtx, gattMethodWriteValue, 0, raw,
		map[string]dbus.Variant{gattKeyType: dbus.MakeVariant(gattWriteRequest)}).Err
	if err != nil {
		return linkFailure(err)
	}
	return nil
}

// loop applies the signals of the connected device.
func (l *centralBearer) loop() {
	defer close(l.loopDone)
	for {
		select {
		case <-l.fragments.done:
			return
		case signal, ok := <-l.queue.events():
			if !ok {
				l.fragments.fail(corebt.ErrLinkLost)
				return
			}
			if !l.handleSignal(signal) {
				return
			}
		}
	}
}

// handleSignal applies one bus signal and reports whether the link survives.
func (l *centralBearer) handleSignal(signal *dbus.Signal) bool {
	if signal == nil {
		return true
	}
	switch signal.Name {
	case signalOwnerChanged:
		if len(signal.Body) < 3 {
			return true
		}
		name, _ := signal.Body[0].(string)
		owner, _ := signal.Body[2].(string)
		if name == serviceName && owner == "" {
			l.fragments.fail(corebt.ErrLinkLost)
			return false
		}
	case signalInterfacesRemoved:
		if len(signal.Body) < 2 {
			return true
		}
		if path, _ := signal.Body[0].(dbus.ObjectPath); path == l.peer.path {
			l.fragments.fail(corebt.ErrLinkLost)
			return false
		}
	case signalPropertiesChanged:
		if len(signal.Body) < 2 {
			return true
		}
		iface, _ := signal.Body[0].(string)
		changed, _ := signal.Body[1].(map[string]dbus.Variant)
		switch iface {
		case bluezGattCharacteristic:
			variant, ok := changed[bluezPropValue]
			if !ok {
				return true
			}
			value, _ := variant.Value().([]byte)
			// Only the downlink carries fragments. The payload of the link is
			// fixed at negotiation, so a control value of the peer is ignored.
			if signal.Path == l.peer.chars.downlink {
				l.fragments.push(value, l.log)
			}
		case bluezDevice:
			if signal.Path != l.peer.path {
				return true
			}
			if variant, ok := changed[bluezPropConnected]; ok {
				if connected, _ := variant.Value().(bool); !connected {
					l.fragments.fail(corebt.ErrLinkLost)
					return false
				}
			}
		}
	}
	return true
}

// readAcquired reads the downlink values of an acquired characteristic.
func (l *centralBearer) readAcquired() {
	defer close(l.fileDone)
	buf := make([]byte, corebt.MaxMTU)
	for {
		if l.fragments.failed() {
			return
		}
		_ = l.notify.SetReadDeadline(time.Now().Add(readSlice))
		n, err := l.notify.Read(buf)
		switch {
		case err == nil && n > 0:
			l.fragments.push(buf[:n], l.log)
		case errors.Is(err, os.ErrDeadlineExceeded):
			continue
		default:
			l.fragments.fail(acquiredFailure(err))
			return
		}
	}
}

// ID returns the in-process token of the peer.
func (l *centralBearer) ID() string { return l.peer.token }

// MTU returns the ATT payload of the link.
func (l *centralBearer) MTU() int { return l.mtu }

// ReadFragment returns the next fragment of the peer.
func (l *centralBearer) ReadFragment(ctx context.Context) ([]byte, error) {
	return l.fragments.read(ctx)
}

// WriteFragment sends one fragment on the uplink.
func (l *centralBearer) WriteFragment(ctx context.Context, fragment []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return l.fragments.write(ctx, fragment, l.mtu, l.send)
}

// send writes one fragment on the acquired or the stable uplink path.
func (l *centralBearer) send(ctx context.Context, fragment []byte) error {
	if l.write != nil {
		return l.writeAcquired(ctx, fragment)
	}
	return l.writeValue(ctx, fragment)
}

// writeValue sends one fragment with a write command on the uplink
// characteristic.
func (l *centralBearer) writeValue(ctx context.Context, fragment []byte) error {
	err := l.bus.Object(serviceName, l.peer.chars.uplink).CallWithContext(
		ctx, gattMethodWriteValue, 0, fragment,
		map[string]dbus.Variant{gattKeyType: dbus.MakeVariant(gattWriteCommand)}).Err
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	mapped := linkFailure(err)
	l.fragments.fail(mapped)
	return mapped
}

// writeAcquired sends one fragment on the acquired uplink file.
func (l *centralBearer) writeAcquired(ctx context.Context, fragment []byte) error {
	for {
		if err := l.contextError(ctx); err != nil {
			return err
		}
		_ = l.write.SetWriteDeadline(time.Now().Add(writeSlice))
		_, err := l.write.Write(fragment)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, os.ErrDeadlineExceeded):
			continue
		default:
			mapped := acquiredFailure(err)
			l.fragments.fail(mapped)
			return mapped
		}
	}
}

// Close ends the link, releases its acquisitions and frees the physical
// connection.
func (l *centralBearer) Close() error {
	l.closeOnce.Do(func() {
		l.fragments.fail(corebt.ErrClosed)
		<-l.loopDone
		if l.notify != nil {
			<-l.fileDone
		}
		l.disconnect()
	})
	return nil
}

// contextError reports the reason a write must stop. A nil result means the
// write may continue.
func (l *centralBearer) contextError(ctx context.Context) error {
	select {
	case <-l.fragments.done:
		return l.fragments.failure()
	default:
	}
	if ctx != nil {
		return ctx.Err()
	}
	return nil
}

// release removes the subscriptions and releases the acquisitions of the link.
func (l *centralBearer) release() {
	if l.downlink {
		stopNotify(l.bus, l.peer.chars.downlink)
	}
	if l.control {
		stopNotify(l.bus, l.peer.chars.control)
	}
	l.queue.close()
	if l.write != nil {
		_ = l.write.Close()
	}
	if l.notify != nil {
		_ = l.notify.Close()
	}
}

// disconnect releases the physical connection. BlueZ keeps it open otherwise
// and the device stays busy for the next session.
func (l *centralBearer) disconnect() {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	_ = l.bus.Object(serviceName, l.peer.path).CallWithContext(ctx, bluezDevice+".Disconnect", 0).Err
}

// acquireCharacteristic takes the optional fast path of a characteristic. A
// daemon without the call returns an error, and the stable method path serves
// that direction.
func acquireCharacteristic(ctx context.Context, bus Bus, path dbus.ObjectPath, method string) (net.Conn, int, error) {
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	call := bus.Object(serviceName, path).CallWithContext(callCtx, method, 0, map[string]dbus.Variant{})
	if call.Err != nil {
		if err := linkFailure(call.Err); err != nil {
			return nil, 0, err
		}
		return nil, 0, corebt.ErrLinkLost
	}
	var fd dbus.UnixFD
	var mtu uint16
	if err := call.Store(&fd, &mtu); err != nil {
		return nil, 0, linkFailure(err)
	}
	if fd < 3 {
		return nil, 0, corebt.ErrLinkLost
	}
	return acquiredConn(int(fd)), int(mtu), nil
}

// acquiredConn takes the descriptor BlueZ hands over and returns a connection
// the runtime poller can interrupt. The original descriptor is closed after the
// duplicate, so closing the connection releases the acquisition.
func acquiredConn(fd int) net.Conn {
	file := os.NewFile(uintptr(fd), "unison-bluetooth")
	if file == nil {
		return nil
	}
	conn, err := net.FileConn(file)
	_ = file.Close()
	if err != nil {
		return nil
	}
	return conn
}

// startNotify subscribes one characteristic of the peer.
func startNotify(ctx context.Context, bus Bus, path dbus.ObjectPath) error {
	return linkFailure(bus.Object(serviceName, path).CallWithContext(
		ctx, gattMethodStartNotify, 0, map[string]dbus.Variant{}).Err)
}

// stopNotify ends the subscription of one characteristic. The call is best
// effort, because the link ended already.
func stopNotify(bus Bus, path dbus.ObjectPath) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	_ = bus.Object(serviceName, path).CallWithContext(ctx, gattMethodStopNotify, 0, map[string]dbus.Variant{}).Err
}

// linkFailure maps a platform failure that ends a link. A context error passes
// through unchanged, so the caller sees its own cancellation.
func linkFailure(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if mapped := centralFailure(err); mapped != nil {
		return mapped
	}
	return corebt.ErrLinkLost
}

// acquiredFailure maps an error of an acquired connection to the link error.
// The peer closes its end when the physical link drops.
func acquiredFailure(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, io.EOF):
		return corebt.ErrLinkLost
	case errors.Is(err, net.ErrClosed):
		return corebt.ErrClosed
	default:
		return corebt.ErrLinkLost
	}
}
