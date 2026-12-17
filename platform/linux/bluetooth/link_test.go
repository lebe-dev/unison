//go:build !windows

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// newLinkBus returns a bus with one powered adapter. Without the fast path the
// acquisition methods fail, so the stable method path serves every direction.
func newLinkBus(t *testing.T, fast bool) *fakeBridge {
	t.Helper()
	bus := newFakeBridge()
	bus.addAdapter("hci0", true)
	if !fast {
		bus.failAcquire(gattMethodAcquireWrite, "org.bluez.Error.NotSupported")
		bus.failAcquire(gattMethodAcquireNotify, "org.bluez.Error.NotSupported")
	}
	return bus
}

// startupLinkBackend starts a backend session with the given metadata.
func startupLinkBackend(t *testing.T, backend *Backend, metadata []byte) {
	t.Helper()
	if err := backend.Start(context.Background(), ports.BluetoothConfig{
		Metadata:  metadata,
		Advertise: true,
	}); err != nil {
		t.Fatalf("start backend: %v", err)
	}
}

// newLinkBackend returns a started backend with the emulated peer device.
func newLinkBackend(t *testing.T, fast bool) (*fakeBridge, *Backend, *centralDevice) {
	t.Helper()
	bus := newLinkBus(t, fast)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("AA:BB:CC:DD:EE:FF"), metadata)
	backend := NewBackendWithBus(bus, Config{})
	t.Cleanup(func() { _ = backend.Close() })
	startupLinkBackend(t, backend, metadata)
	return bus, backend, device
}

// linkConnect scans one burst and connects the emulated peer.
func linkConnect(t *testing.T, backend *Backend) ports.BluetoothLink {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := backend.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	candidate := awaitCandidate(t, events)
	link, err := backend.Connect(context.Background(), candidate)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	return link
}

// linkAccept returns the next peripheral link of the session.
func linkAccept(t *testing.T, backend *Backend) ports.BluetoothLink {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	link, err := backend.Accept(ctx)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	return link
}

// linkMain opens the main channel of a link.
func linkMain(t *testing.T, link ports.BluetoothLink) net.PacketConn {
	t.Helper()
	conn, err := link.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	return conn
}

// linkExchange writes one datagram and checks it on the other channel.
func linkExchange(t *testing.T, from, to net.PacketConn, message []byte) {
	t.Helper()
	if _, err := from.WriteTo(message, nil); err != nil {
		t.Fatalf("write of %d bytes: %v", len(message), err)
	}
	if err := to.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatalf("read deadline: %v", err)
	}
	buf := make([]byte, corebt.MaxDatagramSize)
	n, _, err := to.ReadFrom(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(buf[:n], message) {
		t.Fatalf("read %d bytes that do not match the %d written", n, len(message))
	}
}

// linkMessage returns a datagram of a few fragments at the given payload.
func linkMessage(payload int) []byte {
	size := payload*2 + 13
	if size > 1200 {
		size = 1200
	}
	if size < 40 {
		size = 40
	}
	message := make([]byte, size)
	for index := range message {
		message[index] = byte(index*7 + 1)
	}
	return message
}

// linkSession opens a platform session directly, so a test can drive one
// bearer without the packet layer.
func linkSession(t *testing.T, bus *fakeBridge, metadata []byte) *linuxSession {
	t.Helper()
	radio := NewWithBus(bus, Config{})
	t.Cleanup(func() { _ = radio.Close() })
	platform := &linuxPlatform{radio: radio, log: slog.New(slog.DiscardHandler)}
	session, err := platform.Open(context.Background(), platformbluetooth.Config{
		Metadata:  metadata,
		Advertise: true,
	})
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	linux, ok := session.(*linuxSession)
	if !ok {
		t.Fatalf("session type = %T", session)
	}
	return linux
}

// linkPeer remembers one device and returns its candidate token.
func linkPeer(t *testing.T, session *linuxSession, device *centralDevice, metadata []byte) string {
	t.Helper()
	return storedToken(session.central, device, metadata)
}

// waitWriteLog waits until the central wrote the given number of values.
func waitWriteLog(t *testing.T, bus *fakeBridge, count int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(bus.writeLog()) >= count {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("the central wrote %d values, want %d", len(bus.writeLog()), count)
}

// linkReport returns the ATT payload of the last control report.
func linkReport(t *testing.T, bus *fakeBridge) int {
	t.Helper()
	bus.mu.Lock()
	values := append([][]byte(nil), bus.control...)
	bus.mu.Unlock()
	if len(values) == 0 {
		t.Fatal("no control report")
	}
	payload, err := readReport(values[len(values)-1])
	if err != nil {
		t.Fatalf("control report: %v", err)
	}
	return payload
}

func TestLinkRoundTripFallback(t *testing.T) {
	bus, backend, _ := newLinkBackend(t, false)
	central := linkConnect(t, backend)
	defer func() { _ = central.Close() }()
	peripheral := linkAccept(t, backend)
	defer func() { _ = peripheral.Close() }()

	if central.MTU() != corebt.MinMTU || peripheral.MTU() != corebt.MinMTU {
		t.Fatalf("payload without the fast path is %d and %d", central.MTU(), peripheral.MTU())
	}
	if got := linkReport(t, bus); got != corebt.MinMTU {
		t.Fatalf("reported payload = %d, want %d", got, corebt.MinMTU)
	}

	centralMain := linkMain(t, central)
	peripheralMain := linkMain(t, peripheral)
	linkExchange(t, centralMain, peripheralMain, linkMessage(peripheral.MTU()))
	linkExchange(t, peripheralMain, centralMain, linkMessage(central.MTU()))
}

func TestLinkReportsPayloadBeforeData(t *testing.T) {
	bus, backend, device := newLinkBackend(t, false)
	central := linkConnect(t, backend)
	defer func() { _ = central.Close() }()
	peripheral := linkAccept(t, backend)
	defer func() { _ = peripheral.Close() }()

	log := bus.writeLog()
	if len(log) != 1 || log[0] != device.chars[corebt.ControlUUID] {
		t.Fatalf("the central wrote %v before the first fragment", log)
	}

	centralMain := linkMain(t, central)
	peripheralMain := linkMain(t, peripheral)
	linkExchange(t, centralMain, peripheralMain, linkMessage(peripheral.MTU()))

	log = bus.writeLog()
	if log[0] != device.chars[corebt.ControlUUID] {
		t.Fatalf("the first write went to %q", log[0])
	}
	found := false
	for _, path := range log[1:] {
		if path == device.chars[corebt.UplinkUUID] {
			found = true
		}
	}
	if !found {
		t.Fatalf("no fragment reached the uplink: %v", log)
	}
}

func TestLinkPayloadMatrix(t *testing.T) {
	for _, payload := range []int{20, 64, 182, 244} {
		t.Run(fmt.Sprint(payload), func(t *testing.T) {
			bus, backend, _ := newLinkBackend(t, true)
			bus.setATT(uint16(payload + 3))
			central := linkConnect(t, backend)
			defer func() { _ = central.Close() }()
			peripheral := linkAccept(t, backend)
			defer func() { _ = peripheral.Close() }()

			if central.MTU() != payload {
				t.Fatalf("central payload = %d, want %d", central.MTU(), payload)
			}
			if peripheral.MTU() != payload {
				t.Fatalf("peripheral payload = %d, want %d", peripheral.MTU(), payload)
			}
			if got := linkReport(t, bus); got != payload {
				t.Fatalf("reported payload = %d, want %d", got, payload)
			}

			centralMain := linkMain(t, central)
			peripheralMain := linkMain(t, peripheral)
			linkExchange(t, centralMain, peripheralMain, linkMessage(payload))
			linkExchange(t, peripheralMain, centralMain, linkMessage(payload))
		})
	}
}

func TestLinkPayloadClamp(t *testing.T) {
	cases := map[uint16]int{
		20:  corebt.MinMTU,
		515: corebt.MaxMTU,
	}
	for att, want := range cases {
		t.Run(fmt.Sprint(att), func(t *testing.T) {
			bus, backend, _ := newLinkBackend(t, true)
			bus.setATT(att)
			central := linkConnect(t, backend)
			defer func() { _ = central.Close() }()
			peripheral := linkAccept(t, backend)
			defer func() { _ = peripheral.Close() }()

			if central.MTU() != want || peripheral.MTU() != want {
				t.Fatalf("payload = %d and %d, want %d", central.MTU(), peripheral.MTU(), want)
			}
			if got := linkReport(t, bus); got != want {
				t.Fatalf("reported payload = %d, want %d", got, want)
			}
			centralMain := linkMain(t, central)
			peripheralMain := linkMain(t, peripheral)
			linkExchange(t, centralMain, peripheralMain, linkMessage(want))
		})
	}
}

func TestLinkWriteWindowBlocks(t *testing.T) {
	bus := newLinkBus(t, false)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("AA:BB:CC:DD:EE:FF"), metadata)
	session := linkSession(t, bus, metadata)

	ctx := context.Background()
	peer, err := session.central.Connect(ctx, linkPeer(t, session, device, metadata))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	bearer, err := openCentralLink(ctx, session.bus, peer, nil)
	if err != nil {
		t.Fatalf("open link: %v", err)
	}
	defer func() { _ = bearer.Close() }()

	gate := make(chan struct{})
	bus.setGate(gate)
	defer bus.setGate(nil)

	results := make(chan error, fragmentWindowSize+1)
	fragment := linkMessage(bearer.MTU())[:bearer.MTU()]
	for index := 0; index < fragmentWindowSize; index++ {
		go func() { results <- bearer.WriteFragment(ctx, fragment) }()
	}
	waitWriteLog(t, bus, fragmentWindowSize+1)

	go func() { results <- bearer.WriteFragment(ctx, fragment) }()
	select {
	case err := <-results:
		t.Fatalf("the third fragment returned %v with a full window", err)
	case <-time.After(50 * time.Millisecond):
	}

	close(gate)
	for index := 0; index < fragmentWindowSize+1; index++ {
		select {
		case err := <-results:
			if err != nil {
				t.Fatalf("fragment %d: %v", index, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("fragment %d did not leave the window", index)
		}
	}
}

func TestLinkDisconnectDuringRead(t *testing.T) {
	_, backend, device := newLinkBackend(t, true)
	central := linkConnect(t, backend)
	defer func() { _ = central.Close() }()
	conn := linkMain(t, central)

	result := make(chan error, 1)
	go func() {
		buf := make([]byte, 64)
		_, _, err := conn.ReadFrom(buf)
		result <- err
	}()
	time.Sleep(20 * time.Millisecond)
	device.setConnected(false)

	select {
	case err := <-result:
		if !errors.Is(err, corebt.ErrLinkLost) {
			t.Fatalf("read after the disconnect = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the read did not return after the disconnect")
	}
}

func TestLinkDisconnectDuringWrite(t *testing.T) {
	bus, backend, device := newLinkBackend(t, false)
	central := linkConnect(t, backend)
	defer func() { _ = central.Close() }()
	conn := linkMain(t, central)

	gate := make(chan struct{})
	bus.setGate(gate)
	defer bus.setGate(nil)

	result := make(chan error, 1)
	go func() {
		_, err := conn.WriteTo(linkMessage(central.MTU()), nil)
		result <- err
	}()
	waitWriteLog(t, bus, 2)
	device.setConnected(false)

	select {
	case err := <-result:
		if !errors.Is(err, corebt.ErrLinkLost) {
			t.Fatalf("write after the disconnect = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the write did not return after the disconnect")
	}
	close(gate)
}

func TestLinkAdapterOffClosesLinks(t *testing.T) {
	bus, backend, _ := newLinkBackend(t, true)
	central := linkConnect(t, backend)
	defer func() { _ = central.Close() }()
	conn := linkMain(t, central)

	result := make(chan error, 1)
	go func() {
		buf := make([]byte, 64)
		_, _, err := conn.ReadFrom(buf)
		result <- err
	}()
	time.Sleep(20 * time.Millisecond)
	bus.setPowered(false)

	select {
	case err := <-result:
		if !errors.Is(err, corebt.ErrLinkLost) && !errors.Is(err, context.Canceled) {
			t.Fatalf("read after the adapter went off = %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the link survived the adapter loss")
	}
}

func TestLinkOwnerLossClosesLinks(t *testing.T) {
	bus, backend, _ := newLinkBackend(t, true)
	central := linkConnect(t, backend)
	defer func() { _ = central.Close() }()
	conn := linkMain(t, central)

	result := make(chan error, 1)
	go func() {
		buf := make([]byte, 64)
		_, _, err := conn.ReadFrom(buf)
		result <- err
	}()
	time.Sleep(20 * time.Millisecond)
	bus.setOwner(false)

	select {
	case err := <-result:
		if !errors.Is(err, corebt.ErrLinkLost) && !errors.Is(err, context.Canceled) {
			t.Fatalf("read after the service loss = %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the link survived the service loss")
	}
}

func TestLinkLateSignalsStayInTheirGeneration(t *testing.T) {
	bus := newLinkBus(t, false)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("AA:BB:CC:DD:EE:FF"), metadata)
	session := linkSession(t, bus, metadata)
	ctx := context.Background()

	first, err := session.central.Connect(ctx, linkPeer(t, session, device, metadata))
	if err != nil {
		t.Fatalf("first connect: %v", err)
	}
	old, err := openCentralLink(ctx, session.bus, first, nil)
	if err != nil {
		t.Fatalf("first link: %v", err)
	}
	if err := old.Close(); err != nil {
		t.Fatalf("close first link: %v", err)
	}

	// A value of the closed generation must not reach a later one.
	pushDownlink(t, bus, []byte("stale"))

	second, err := session.central.Connect(ctx, linkPeer(t, session, device, metadata))
	if err != nil {
		t.Fatalf("second connect: %v", err)
	}
	fresh, err := openCentralLink(ctx, session.bus, second, nil)
	if err != nil {
		t.Fatalf("second link: %v", err)
	}
	defer func() { _ = fresh.Close() }()

	if value, ok := readWithin(t, fresh, 100*time.Millisecond); ok {
		t.Fatalf("the new generation received the stale value %q", value)
	}
	pushDownlink(t, bus, []byte("fresh"))
	value, ok := readWithin(t, fresh, time.Second)
	if !ok {
		t.Fatal("the new generation received no value")
	}
	if string(value) != "fresh" {
		t.Fatalf("the new generation received %q", value)
	}
}

func TestLinkPeripheralLateValuesStayInTheirGeneration(t *testing.T) {
	bus := newLinkBus(t, false)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("AA:BB:CC:DD:EE:FF"), metadata)
	session := linkSession(t, bus, metadata)
	ctx := context.Background()

	peer, err := session.central.Connect(ctx, linkPeer(t, session, device, metadata))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	central, err := openCentralLink(ctx, session.bus, peer, nil)
	if err != nil {
		t.Fatalf("open central link: %v", err)
	}
	first, err := session.Accept(time.Second)
	if err != nil {
		t.Fatalf("accept first: %v", err)
	}
	if err := routeWrite(bus, device, PeripheralUplink, []byte("stale")); err != nil {
		t.Fatalf("write to the first generation: %v", err)
	}
	if value, ok := readWithin(t, first, time.Second); !ok || string(value) != "stale" {
		t.Fatalf("the first generation received %q", value)
	}
	if err := central.Close(); err != nil {
		t.Fatalf("close central link: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first link: %v", err)
	}

	second, err := session.central.Connect(ctx, linkPeer(t, session, device, metadata))
	if err != nil {
		t.Fatalf("second connect: %v", err)
	}
	again, err := openCentralLink(ctx, session.bus, second, nil)
	if err != nil {
		t.Fatalf("open second central link: %v", err)
	}
	defer func() { _ = again.Close() }()
	link, err := session.Accept(time.Second)
	if err != nil {
		t.Fatalf("accept second: %v", err)
	}
	defer func() { _ = link.Close() }()

	if value, ok := readWithin(t, link, 100*time.Millisecond); ok {
		t.Fatalf("the second generation received the stale value %q", value)
	}
	if err := routeWrite(bus, device, PeripheralUplink, []byte("fresh")); err != nil {
		t.Fatalf("write to the second generation: %v", err)
	}
	value, ok := readWithin(t, link, time.Second)
	if !ok || string(value) != "fresh" {
		t.Fatalf("the second generation received %q", value)
	}
}

func TestLinkConcurrentLinks(t *testing.T) {
	bus := newLinkBus(t, true)
	metadata := centralMetadata(t)
	bus.addDevice(centralDevicePath("AA:BB:CC:DD:EE:01"), metadata)
	bus.addDevice(centralDevicePath("AA:BB:CC:DD:EE:02"), metadata)
	backend := NewBackendWithBus(bus, Config{})
	t.Cleanup(func() { _ = backend.Close() })
	startupLinkBackend(t, backend, metadata)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := backend.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	firstCandidate := awaitCandidate(t, events)
	secondCandidate := awaitCandidate(t, events)
	firstLink, err := backend.Connect(context.Background(), firstCandidate)
	if err != nil {
		t.Fatalf("connect first: %v", err)
	}
	defer func() { _ = firstLink.Close() }()
	secondLink, err := backend.Connect(context.Background(), secondCandidate)
	if err != nil {
		t.Fatalf("connect second: %v", err)
	}
	defer func() { _ = secondLink.Close() }()
	if firstLink.Peer().String() == secondLink.Peer().String() {
		t.Fatal("the two links carry one peer")
	}

	firstPeripheral := linkAccept(t, backend)
	defer func() { _ = firstPeripheral.Close() }()
	secondPeripheral := linkAccept(t, backend)
	defer func() { _ = secondPeripheral.Close() }()

	firstConn := linkMain(t, firstLink)
	secondConn := linkMain(t, secondLink)
	firstReceive := linkMain(t, firstPeripheral)
	secondReceive := linkMain(t, secondPeripheral)
	firstMessage := bytes.Repeat([]byte{0x11}, 120)
	secondMessage := bytes.Repeat([]byte{0x22}, 120)
	if _, err := firstConn.WriteTo(firstMessage, nil); err != nil {
		t.Fatalf("write first: %v", err)
	}
	if _, err := secondConn.WriteTo(secondMessage, nil); err != nil {
		t.Fatalf("write second: %v", err)
	}

	got := map[string]int{}
	for _, conn := range []net.PacketConn{firstReceive, secondReceive} {
		if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatalf("read deadline: %v", err)
		}
		buf := make([]byte, corebt.MaxDatagramSize)
		n, _, err := conn.ReadFrom(buf)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		got[string(buf[:n])]++
	}
	if got[string(firstMessage)] != 1 || got[string(secondMessage)] != 1 || len(got) != 2 {
		t.Fatalf("the generations received %d messages: %v", len(got), got)
	}
}

func TestLinkReconnectCreatesAGeneration(t *testing.T) {
	_, backend, _ := newLinkBackend(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := backend.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	candidate := awaitCandidate(t, events)
	central, err := backend.Connect(context.Background(), candidate)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	peripheral := linkAccept(t, backend)
	firstID := peripheral.Peer().String()

	if err := central.Close(); err != nil {
		t.Fatalf("close central link: %v", err)
	}
	if err := peripheral.Close(); err != nil {
		t.Fatalf("close peripheral link: %v", err)
	}

	again, err := backend.Connect(context.Background(), candidate)
	if err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	defer func() { _ = again.Close() }()
	reconnected := linkAccept(t, backend)
	defer func() { _ = reconnected.Close() }()
	if reconnected.Peer().String() == firstID {
		t.Fatalf("the reconnect reused the link %q", firstID)
	}
	centralMain := linkMain(t, again)
	peripheralMain := linkMain(t, reconnected)
	linkExchange(t, centralMain, peripheralMain, linkMessage(reconnected.MTU()))
}

// pushDownlink delivers one downlink value of the local application.
func pushDownlink(t *testing.T, bus *fakeBridge, value []byte) {
	t.Helper()
	err := bus.Emit(peripheralDownlinkPath, signalPropertiesChanged,
		peripheralIfaceCharacteristic,
		map[string]dbus.Variant{peripheralPropValue: dbus.MakeVariant(value)},
		[]string{},
	)
	if err != nil {
		t.Fatalf("emit downlink: %v", err)
	}
}

// routeWrite writes one value to a characteristic of the local application.
func routeWrite(bus *fakeBridge, device *centralDevice, kind PeripheralCharacteristic, value []byte) error {
	return bus.routeWrite(kind, device.path, value, gattWriteCommand)
}

// readWithin returns one value of a bearer within the wait.
func readWithin(t *testing.T, bearer interface {
	ReadFragment(context.Context) ([]byte, error)
}, wait time.Duration) ([]byte, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	value, err := bearer.ReadFragment(ctx)
	if err != nil {
		return nil, false
	}
	return value, true
}

func TestLinkMixedFastPath(t *testing.T) {
	bus := newLinkBus(t, true)
	bus.failAcquire(gattMethodAcquireNotify, "org.bluez.Error.NotSupported")
	metadata := centralMetadata(t)
	bus.addDevice(centralDevicePath("AA:BB:CC:DD:EE:FF"), metadata)
	backend := NewBackendWithBus(bus, Config{})
	t.Cleanup(func() { _ = backend.Close() })
	startupLinkBackend(t, backend, metadata)
	bus.setATT(67)

	central := linkConnect(t, backend)
	defer func() { _ = central.Close() }()
	peripheral := linkAccept(t, backend)
	defer func() { _ = peripheral.Close() }()
	if central.MTU() != 64 || peripheral.MTU() != 64 {
		t.Fatalf("payload = %d and %d", central.MTU(), peripheral.MTU())
	}

	centralMain := linkMain(t, central)
	peripheralMain := linkMain(t, peripheral)
	linkExchange(t, centralMain, peripheralMain, linkMessage(64))
	linkExchange(t, peripheralMain, centralMain, linkMessage(64))
}

func TestLinkFragmentBeforeReport(t *testing.T) {
	bus := newLinkBus(t, false)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("AA:BB:CC:DD:EE:FF"), metadata)
	session := linkSession(t, bus, metadata)

	if err := routeWrite(bus, device, PeripheralUplink, []byte("early")); err != nil {
		t.Fatalf("write the fragment: %v", err)
	}
	link, err := session.Accept(time.Second)
	if err != nil {
		t.Fatalf("accept link: %v", err)
	}
	defer func() { _ = link.Close() }()

	if link.MTU() != corebt.MinMTU {
		t.Fatalf("payload without a report = %d, want %d", link.MTU(), corebt.MinMTU)
	}
	value, ok := readWithin(t, link, time.Second)
	if !ok || string(value) != "early" {
		t.Fatalf("the first fragment = %q (%v), want %q", value, ok, "early")
	}
}

func TestLinkIgnoresAMalformedControlReport(t *testing.T) {
	bus := newLinkBus(t, false)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("AA:BB:CC:DD:EE:FF"), metadata)
	session := linkSession(t, bus, metadata)
	ctx := context.Background()

	peer, err := session.central.Connect(ctx, linkPeer(t, session, device, metadata))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	central, err := openCentralLink(ctx, session.bus, peer, nil)
	if err != nil {
		t.Fatalf("open central link: %v", err)
	}
	defer func() { _ = central.Close() }()
	link, err := session.Accept(time.Second)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	defer func() { _ = link.Close() }()

	if err := routeWrite(bus, device, PeripheralControl, []byte{corebt.ControlMTUReport}); err != nil {
		t.Fatalf("write the malformed report: %v", err)
	}
	if err := routeWrite(bus, device, PeripheralUplink, []byte("data")); err != nil {
		t.Fatalf("write a fragment: %v", err)
	}
	value, ok := readWithin(t, link, time.Second)
	if !ok || string(value) != "data" {
		t.Fatalf("the link delivered %q after a malformed report", value)
	}
	if getErr := link.(*peripheralBearer).fragments.failure(); getErr != nil {
		t.Fatalf("the malformed report closed the link with %v", getErr)
	}
}

func TestControlPayloadMath(t *testing.T) {
	cases := map[int]int{
		20:   corebt.MinMTU,
		23:   20,
		67:   64,
		515:  corebt.MaxMTU,
		4096: corebt.MaxMTU,
	}
	for att, want := range cases {
		if got := reportPayload(att); got != want {
			t.Fatalf("reportPayload(%d) = %d, want %d", att, got, want)
		}
	}

	raw, err := encodeReport(244)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	payload, err := readReport(raw)
	if err != nil || payload != 244 {
		t.Fatalf("read = %d, %v", payload, err)
	}
	for _, value := range [][]byte{nil, {0x04}, {0x05, 0x00, 0x14}, {0x04, 0x00}, {0x04, 0xff, 0xff}} {
		if _, err := readReport(value); !errors.Is(err, corebt.ErrInconsistent) {
			t.Fatalf("readReport(%x) = %v", value, err)
		}
	}
}
