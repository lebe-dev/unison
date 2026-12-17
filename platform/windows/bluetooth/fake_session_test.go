//go:build !btspike

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// fakeRoles builds a fresh central and peripheral over the fakes for one
// session, so a restart cannot reuse a closed peripheral.
type fakeRoles struct {
	t        *testing.T
	metadata []byte
	attMTU   int
	linkFn   func() clientLink

	mu     sync.Mutex
	builds []*fakeRolesBuild
}

// fakeRolesBuild holds the fakes of one built session.
type fakeRolesBuild struct {
	server *fakeServerPlatform
	client *fakePlatform
	roles  sessionRoles
}

// newFakeRoles returns a builder with a 512-byte central payload.
func newFakeRoles(t *testing.T) *fakeRoles {
	t.Helper()
	return &fakeRoles{
		t:        t,
		metadata: validMetadata(t),
		attMTU:   515,
	}
}

// build returns one session pair over fresh fakes.
func (f *fakeRoles) build(_ context.Context, cfg platformbluetooth.Config) (sessionRoles, error) {
	server := newFakePlatform()
	client := &fakePlatform{
		watcher:  &fakeWatcher{},
		metadata: f.metadata,
	}
	if f.linkFn != nil {
		client.link = f.linkFn()
	} else {
		client.link = newFakeClientLink(f.attMTU)
	}
	central := newCentral(nil, client)
	peripheral := newPeripheral(server, PeripheralConfig{
		Metadata:  cfg.Metadata,
		Advertise: cfg.Advertise,
	})
	entry := &fakeRolesBuild{
		server: server,
		client: client,
		roles:  sessionRoles{central: central, peripheral: peripheral},
	}
	f.mu.Lock()
	f.builds = append(f.builds, entry)
	f.mu.Unlock()
	return entry.roles, nil
}

// latest returns the most recent build.
func (f *fakeRoles) latest() *fakeRolesBuild {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.builds) == 0 {
		return nil
	}
	return f.builds[len(f.builds)-1]
}

// count returns the number of builds.
func (f *fakeRoles) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.builds)
}

// newTestPlatform returns a platform over the given source with the fake roles.
func newTestPlatform(t *testing.T, src source, roles *fakeRoles) *windowsPlatform {
	t.Helper()
	radio := newRadio(src)
	t.Cleanup(func() { _ = radio.Close() })
	platform := newWindowsPlatform(radio)
	if roles != nil {
		platform.build = roles.build
	}
	return platform
}

// readySource returns a source with a full adapter and one working radio.
func readySource() *fakeSource {
	roles := fullRoles()
	device, _ := newFakeDevice(&roles, RadioStateOn)
	return &fakeSource{devices: []Device{device}, access: AccessAllowed}
}

// newFakeWindowsPlatform returns a platform with a ready source and fake roles.
func newFakeWindowsPlatform(t *testing.T, roles *fakeRoles) (*windowsPlatform, *fakeSource) {
	t.Helper()
	src := readySource()
	return newTestPlatform(t, src, roles), src
}

// newFakeWindowsBackend returns a backend over the fake source and roles.
func newFakeWindowsBackend(t *testing.T, roles *fakeRoles) (*Backend, *fakeSource) {
	t.Helper()
	platform, src := newFakeWindowsPlatform(t, roles)
	radio := platform.radio
	backend := &Backend{
		Backend:  platformbluetooth.New(platform),
		radio:    radio,
		platform: platform,
	}
	t.Cleanup(func() { _ = backend.Close() })
	return backend, src
}

// openTestSession opens one session directly through the platform.
func openTestSession(t *testing.T, platform *windowsPlatform) *windowsSession {
	t.Helper()
	opened, err := platform.Open(context.Background(), platformbluetooth.Config{
		Metadata:  validMetadata(t),
		Advertise: true,
	})
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	session, ok := opened.(*windowsSession)
	if !ok {
		t.Fatalf("session type = %T", opened)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// scanCandidate runs one burst and returns the first candidate.
func scanCandidate(t *testing.T, session *windowsSession, build *fakeRolesBuild, address uint64) platformbluetooth.Candidate {
	t.Helper()
	if err := session.StartScan(); err != nil {
		t.Fatalf("start scan: %v", err)
	}
	build.client.watcher.emit(advertisement{address: address, service: true})
	candidate, err := session.NextCandidate(3 * time.Second)
	if err != nil {
		t.Fatalf("next candidate: %v", err)
	}
	if err := session.StopScan(); err != nil {
		t.Fatalf("stop scan: %v", err)
	}
	return candidate
}

// acceptClient creates one peripheral generation and accepts its link.
func acceptClient(t *testing.T, session *windowsSession, server *fakeServerPlatform, ref clientRef, payload int) platformbluetooth.Link {
	t.Helper()
	report, err := corebt.EncodeMTUReport(payload)
	if err != nil {
		t.Fatalf("encode report: %v", err)
	}
	if outcome := server.raiseWrite(ref, CharacteristicControl, report, 0, false); outcome.status != writeAccepted {
		t.Fatal("the control write was rejected")
	}
	server.raiseSubscribed(ref, true, payload)
	link, err := session.Accept(3 * time.Second)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	return link
}

// bearerChannels opens the main and pairing channels of one bearer.
func bearerChannels(t *testing.T, bearer platformbluetooth.Link) (*corebt.Link, net.PacketConn, net.PacketConn) {
	t.Helper()
	link, err := corebt.NewLink(context.Background(), bearer, corebt.LinkConfig{
		Local: corebt.NewAddr("local"),
		Peer:  corebt.NewAddr(bearer.ID()),
	})
	if err != nil {
		t.Fatalf("new link: %v", err)
	}
	t.Cleanup(func() { _ = link.Close() })
	main, err := link.Open(corebt.ChannelMain)
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	pairing, err := link.Open(corebt.ChannelPairing)
	if err != nil {
		t.Fatalf("open pairing: %v", err)
	}
	return link, main, pairing
}

// writeChannel writes one datagram and returns the fragments that reached the
// bearer.
func writeChannel(t *testing.T, conn net.PacketConn, message string) {
	t.Helper()
	if _, err := conn.WriteTo([]byte(message), nil); err != nil {
		t.Fatalf("write %q: %v", message, err)
	}
}

// readChannel reads one datagram of a channel.
func readChannel(t *testing.T, conn net.PacketConn, want string) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatalf("read deadline: %v", err)
	}
	buf := make([]byte, corebt.MaxDatagramSize)
	n, _, err := conn.ReadFrom(buf)
	if err != nil {
		t.Fatalf("read %q: %v", want, err)
	}
	if string(buf[:n]) != want {
		t.Fatalf("read %q, want %q", buf[:n], want)
	}
}

// fragment splits a datagram at the given payload.
func fragment(t *testing.T, message string, channel corebt.Channel, packetID uint32, mtu int) [][]byte {
	t.Helper()
	fragments, err := corebt.Split([]byte(message), channel, packetID, mtu)
	if err != nil {
		t.Fatalf("split %q: %v", message, err)
	}
	return fragments
}

func TestPlatformOpenRequiresTheRadio(t *testing.T) {
	cases := map[string]struct {
		source *fakeSource
		want   error
	}{
		"unsupported": {source: &fakeSource{access: AccessAllowed}, want: ports.ErrBluetoothUnsupported},
		"denied": {
			source: &fakeSource{
				devices: func() []Device {
					roles := fullRoles()
					device, _ := newFakeDevice(&roles, RadioStateOn)
					return []Device{device}
				}(),
				access: AccessDeniedByUser,
			},
			want: ports.ErrBluetoothPermission,
		},
		"off": {
			source: func() *fakeSource {
				roles := fullRoles()
				device, _ := newFakeDevice(&roles, RadioStateOff)
				return &fakeSource{devices: []Device{device}, access: AccessAllowed}
			}(),
			want: ports.ErrBluetoothOff,
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			roles := newFakeRoles(t)
			platform := newTestPlatform(t, testCase.source, roles)
			_, err := platform.Open(context.Background(), platformbluetooth.Config{Metadata: validMetadata(t)})
			if !errors.Is(err, testCase.want) {
				t.Fatalf("open = %v, want %v", err, testCase.want)
			}
			if roles.count() != 0 {
				t.Fatal("an unusable radio opened a session")
			}
		})
	}
}

func TestPlatformOpenRejectsCanceledContext(t *testing.T) {
	roles := newFakeRoles(t)
	platform, _ := newFakeWindowsPlatform(t, roles)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := platform.Open(ctx, platformbluetooth.Config{Metadata: validMetadata(t)}); !errors.Is(err, context.Canceled) {
		t.Fatalf("open = %v, want context.Canceled", err)
	}
	if roles.count() != 0 {
		t.Fatal("a canceled open built a session")
	}
}

func TestPeripheralStartFailureMapping(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want error
	}{
		{name: "metadata", err: ErrPeripheralMetadata, want: platformbluetooth.ErrConfig},
		{name: "canceled", err: context.Canceled, want: context.Canceled},
		{name: "closed radio", err: errRadioClosed, want: corebt.ErrClosed},
		{name: "unknown", err: errors.New("start failed"), want: ports.ErrBluetoothBusy},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := peripheralStartFailure(test.err); !errors.Is(got, test.want) {
				t.Fatalf("peripheralStartFailure = %v, want %v", got, test.want)
			}
		})
	}
}

func TestPlatformOpenRequiresBothRoles(t *testing.T) {
	cases := map[string]Roles{
		"no peripheral": {LowEnergy: true, Central: true},
		"no central":    {LowEnergy: true, Peripheral: true},
	}
	for name, adapterRoles := range cases {
		t.Run(name, func(t *testing.T) {
			device, _ := newFakeDevice(&adapterRoles, RadioStateOn)
			src := &fakeSource{devices: []Device{device}, access: AccessAllowed}
			roles := newFakeRoles(t)
			platform := newTestPlatform(t, src, roles)
			_, err := platform.Open(context.Background(), platformbluetooth.Config{Metadata: validMetadata(t)})
			if !errors.Is(err, ports.ErrBluetoothUnsupported) {
				t.Fatalf("open = %v", err)
			}
			if roles.count() != 0 {
				t.Fatal("a missing role opened a session")
			}
		})
	}
}

func TestPlatformOpenValidatesMetadata(t *testing.T) {
	roles := newFakeRoles(t)
	src := readySource()
	platform := newTestPlatform(t, src, roles)
	_, err := platform.Open(context.Background(), platformbluetooth.Config{
		Metadata: make([]byte, corebt.MaxMetadataSize+1),
	})
	if !errors.Is(err, platformbluetooth.ErrConfig) {
		t.Fatalf("open = %v", err)
	}
	_, _, watches, _, _ := src.stats()
	if watches != 0 {
		t.Fatal("an invalid metadata record started the adapter subscription")
	}
}

func TestPlatformOpenReportsBusy(t *testing.T) {
	roles := newFakeRoles(t)
	platform, _ := newFakeWindowsPlatform(t, roles)
	first := openTestSession(t, platform)

	if _, err := platform.Open(context.Background(), platformbluetooth.Config{Metadata: validMetadata(t)}); !errors.Is(err, ports.ErrBluetoothBusy) {
		t.Fatalf("second open = %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first session: %v", err)
	}

	again := openTestSession(t, platform)
	if again == first {
		t.Fatal("the platform reused a closed session")
	}
	if roles.count() != 2 {
		t.Fatalf("built %d sessions, want 2", roles.count())
	}
}

func TestSessionBothRoles(t *testing.T) {
	for _, payload := range []int{corebt.MinMTU, corebt.MaxMTU} {
		t.Run(fmt.Sprint(payload), func(t *testing.T) {
			roles := newFakeRoles(t)
			roles.attMTU = payload + 3
			platform, _ := newFakeWindowsPlatform(t, roles)
			session := openTestSession(t, platform)
			build := roles.latest()

			candidate := scanCandidate(t, session, build, 0x2211)
			if _, err := session.NextCandidate(100 * time.Millisecond); !errors.Is(err, platformbluetooth.ErrTimeout) {
				t.Fatalf("candidate wait after stop = %v", err)
			}
			central, err := session.Connect(context.Background(), candidate.ID)
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			t.Cleanup(func() { _ = central.Close() })
			if central.MTU() != payload {
				t.Fatalf("central payload = %d, want %d", central.MTU(), payload)
			}
			if central.ID() != candidate.ID {
				t.Fatalf("central ID = %q, want %q", central.ID(), candidate.ID)
			}

			peripheral := acceptClient(t, session, build.server, testRef("device-1", 1), payload)
			t.Cleanup(func() { _ = peripheral.Close() })
			if peripheral.MTU() != payload {
				t.Fatalf("peripheral payload = %d, want %d", peripheral.MTU(), payload)
			}
			if !strings.HasPrefix(peripheral.ID(), "peer-") {
				t.Fatalf("peripheral ID is not a redacted label: %q", peripheral.ID())
			}

			centralLink, centralMain, centralPairing := bearerChannels(t, central)
			peripheralLink, peripheralMain, peripheralPairing := bearerChannels(t, peripheral)

			// The central writes both channels to the peer.
			centralMainParts := fragment(t, "central-main", corebt.ChannelMain, 10, central.MTU())
			centralPairParts := fragment(t, "central-pair", corebt.ChannelPairing, 11, central.MTU())
			writeChannel(t, centralMain, "central-main")
			writeChannel(t, centralPairing, "central-pair")
			uplink, _ := build.client.link.(*fakeClientLink).written()
			if len(uplink) != len(centralMainParts)+len(centralPairParts) {
				t.Fatalf("the central wrote %d fragments", len(uplink))
			}
			for index := range centralMainParts {
				if uplink[index][1] != byte(corebt.ChannelMain) {
					t.Fatalf("central fragment %d is on channel %d", index, uplink[index][1])
				}
			}
			for index := range centralPairParts {
				if uplink[len(centralMainParts)+index][1] != byte(corebt.ChannelPairing) {
					t.Fatalf("central pairing fragment %d is on channel %d", index, uplink[len(centralMainParts)+index][1])
				}
			}

			// The central reads both channels from the peer.
			for _, part := range fragment(t, "to-central-main", corebt.ChannelMain, 11, central.MTU()) {
				build.client.link.(*fakeClientLink).downlink <- part
			}
			readChannel(t, centralMain, "to-central-main")
			for _, part := range fragment(t, "to-central-pair", corebt.ChannelPairing, 12, central.MTU()) {
				build.client.link.(*fakeClientLink).downlink <- part
			}
			readChannel(t, centralPairing, "to-central-pair")

			// The peripheral notifies both channels to the peer.
			peripheralMainParts := fragment(t, "peripheral-main", corebt.ChannelMain, 20, peripheral.MTU())
			writeChannel(t, peripheralMain, "peripheral-main")
			waitFor(t, "main notification", func() bool { return build.server.pendingCount() == len(peripheralMainParts) })
			for range peripheralMainParts {
				build.server.completeOne(nil)
			}
			peripheralPairParts := fragment(t, "peripheral-pair", corebt.ChannelPairing, 21, peripheral.MTU())
			writeChannel(t, peripheralPairing, "peripheral-pair")
			waitFor(t, "pairing notification", func() bool { return build.server.pendingCount() == len(peripheralPairParts) })
			for range peripheralPairParts {
				build.server.completeOne(nil)
			}
			delivered := build.server.deliveredValues()
			if len(delivered) != len(peripheralMainParts)+len(peripheralPairParts) {
				t.Fatalf("the peripheral delivered %d values", len(delivered))
			}
			for index := range peripheralMainParts {
				if delivered[index][1] != byte(corebt.ChannelMain) {
					t.Fatalf("peripheral fragment %d is on channel %d", index, delivered[index][1])
				}
			}
			for index := range peripheralPairParts {
				if delivered[len(peripheralMainParts)+index][1] != byte(corebt.ChannelPairing) {
					t.Fatalf("peripheral pairing fragment %d is on channel %d", index, delivered[len(peripheralMainParts)+index][1])
				}
			}

			// The peripheral reads both channels from the peer.
			ref := testRef("device-1", 1)
			for _, part := range fragment(t, "to-peripheral-main", corebt.ChannelMain, 21, peripheral.MTU()) {
				build.server.raiseWrite(ref, CharacteristicUplink, part, 0, false)
			}
			readChannel(t, peripheralMain, "to-peripheral-main")
			for _, part := range fragment(t, "to-peripheral-pair", corebt.ChannelPairing, 22, peripheral.MTU()) {
				build.server.raiseWrite(ref, CharacteristicUplink, part, 0, false)
			}
			readChannel(t, peripheralPairing, "to-peripheral-pair")

			if err := centralLink.Err(); err != nil {
				t.Fatalf("central link ended: %v", err)
			}
			if err := peripheralLink.Err(); err != nil {
				t.Fatalf("peripheral link ended: %v", err)
			}
		})
	}
}

func TestSessionDuplicateAccept(t *testing.T) {
	roles := newFakeRoles(t)
	platform, _ := newFakeWindowsPlatform(t, roles)
	session := openTestSession(t, platform)
	build := roles.latest()

	part := fragment(t, "a", corebt.ChannelMain, 1, corebt.MinMTU)[0]
	ref := testRef("device-1", 1)
	for range 3 {
		if outcome := build.server.raiseWrite(ref, CharacteristicUplink, part, 0, false); outcome.status != writeAccepted {
			t.Fatal("the uplink write was rejected")
		}
	}
	first, err := session.Accept(time.Second)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if _, err := session.Accept(100 * time.Millisecond); !errors.Is(err, platformbluetooth.ErrTimeout) {
		t.Fatalf("duplicate accept = %v", err)
	}
	firstID := first.ID()
	_ = first.Close()

	reconnect := testRef("device-1", 2)
	if outcome := build.server.raiseWrite(reconnect, CharacteristicUplink, part, 0, false); outcome.status != writeAccepted {
		t.Fatal("the reconnect write was rejected")
	}
	second, err := session.Accept(time.Second)
	if err != nil {
		t.Fatalf("second accept: %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })
	if second.ID() == firstID {
		t.Fatalf("the reconnect reused the link %q", firstID)
	}
}

func TestSessionLateCallbacks(t *testing.T) {
	roles := newFakeRoles(t)
	platform, _ := newFakeWindowsPlatform(t, roles)
	session := openTestSession(t, platform)
	build := roles.latest()

	ref := testRef("device-1", 1)
	link := acceptClient(t, session, build.server, ref, corebt.MinMTU)
	if err := link.Close(); err != nil {
		t.Fatalf("close link: %v", err)
	}
	part := fragment(t, "late", corebt.ChannelMain, 2, corebt.MinMTU)[0]
	if outcome := build.server.raiseWrite(ref, CharacteristicUplink, part, 0, false); outcome.status != writeRejected {
		t.Fatal("a write of a closed generation was accepted")
	}
	if _, err := session.Accept(100 * time.Millisecond); !errors.Is(err, platformbluetooth.ErrTimeout) {
		t.Fatalf("accept after a late write = %v", err)
	}

	if err := session.Close(); err != nil {
		t.Fatalf("close session: %v", err)
	}
	if _, err := session.Accept(100 * time.Millisecond); !errors.Is(err, corebt.ErrClosed) {
		t.Fatalf("accept after close = %v", err)
	}
	if outcome := build.server.raiseWrite(ref, CharacteristicUplink, part, 0, false); outcome.status != writeRejected {
		t.Fatal("a write after close was accepted")
	}
	if err := session.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}

func TestLinkCentralMTU(t *testing.T) {
	cases := map[int]int{
		20:   corebt.MinMTU,
		23:   corebt.MinMTU,
		515:  corebt.MaxMTU,
		4096: corebt.MaxMTU,
	}
	for att, want := range cases {
		t.Run(fmt.Sprint(att), func(t *testing.T) {
			roles := newFakeRoles(t)
			roles.attMTU = att
			platform, _ := newFakeWindowsPlatform(t, roles)
			session := openTestSession(t, platform)
			build := roles.latest()
			candidate := scanCandidate(t, session, build, 0x3311)
			link, err := session.Connect(context.Background(), candidate.ID)
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			t.Cleanup(func() { _ = link.Close() })
			if link.MTU() != want {
				t.Fatalf("payload = %d, want %d", link.MTU(), want)
			}
			_, control := build.client.link.(*fakeClientLink).written()
			if len(control) != 1 {
				t.Fatalf("the central wrote %d control values", len(control))
			}
			reported, err := corebt.DecodeMTUReport(control[0])
			if err != nil {
				t.Fatalf("control report: %v", err)
			}
			if reported != want {
				t.Fatalf("reported payload = %d, want %d", reported, want)
			}
		})
	}
}

func TestLinkPeripheralMTU(t *testing.T) {
	cases := []struct {
		name         string
		payload      int
		notification int
		want         int
	}{
		{name: "minimum", payload: 20, notification: 20, want: 20},
		{name: "middle", payload: 257, notification: 257, want: 257},
		{name: "maximum", payload: 512, notification: 512, want: 512},
		{name: "notification limit", payload: 512, notification: 64, want: 64},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			roles := newFakeRoles(t)
			platform, _ := newFakeWindowsPlatform(t, roles)
			session := openTestSession(t, platform)
			build := roles.latest()
			ref := testRef("device-1", 1)
			report, err := corebt.EncodeMTUReport(testCase.payload)
			if err != nil {
				t.Fatalf("encode report: %v", err)
			}
			build.server.raiseWrite(ref, CharacteristicControl, report, 0, false)
			build.server.raiseSubscribed(ref, true, testCase.notification)
			link, err := session.Accept(time.Second)
			if err != nil {
				t.Fatalf("accept: %v", err)
			}
			t.Cleanup(func() { _ = link.Close() })
			if link.MTU() != testCase.want {
				t.Fatalf("payload = %d, want %d", link.MTU(), testCase.want)
			}
		})
	}
}

// gatedClientLink wraps the central fake link and holds every uplink write on a
// gate, so a test can observe the credit window.
type gatedClientLink struct {
	*fakeClientLink
	gate    chan struct{}
	entered chan struct{}

	mu       sync.Mutex
	inflight int
	peak     int
}

// WriteUplink records the entry and waits for the gate.
func (l *gatedClientLink) WriteUplink(ctx context.Context, value []byte) error {
	l.mu.Lock()
	l.inflight++
	if l.inflight > l.peak {
		l.peak = l.inflight
	}
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.inflight--
		l.mu.Unlock()
	}()

	select {
	case l.entered <- struct{}{}:
	default:
	}
	select {
	case <-l.gate:
	case <-ctx.Done():
		return ctx.Err()
	}
	return l.fakeClientLink.WriteUplink(ctx, value)
}

// maxInFlight returns the largest number of concurrent uplink writes.
func (l *gatedClientLink) maxInFlight() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.peak
}

func TestLinkCreditWindow(t *testing.T) {
	gated := &gatedClientLink{
		fakeClientLink: newFakeClientLink(515),
		gate:           make(chan struct{}),
		entered:        make(chan struct{}, 8),
	}
	roles := newFakeRoles(t)
	roles.linkFn = func() clientLink { return gated }
	platform, _ := newFakeWindowsPlatform(t, roles)
	session := openTestSession(t, platform)
	build := roles.latest()
	candidate := scanCandidate(t, session, build, 0x4411)
	bearer, err := session.Connect(context.Background(), candidate.ID)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = bearer.Close() })
	_, main, _ := bearerChannels(t, bearer)

	results := make(chan error, 3)
	for range 3 {
		go func() {
			_, err := main.WriteTo([]byte("credit"), nil)
			results <- err
		}()
	}
	for index := range 2 {
		select {
		case <-gated.entered:
		case <-time.After(2 * time.Second):
			t.Fatalf("fragment %d did not enter the window", index)
		}
	}
	select {
	case <-gated.entered:
		t.Fatal("a third fragment entered the two-credit window")
	case <-time.After(50 * time.Millisecond):
	}
	if got := gated.maxInFlight(); got != corebt.DefaultCredits {
		t.Fatalf("peak in-flight fragments = %d, want %d", got, corebt.DefaultCredits)
	}

	close(gated.gate)
	for index := range 3 {
		select {
		case err := <-results:
			if err != nil {
				t.Fatalf("write %d: %v", index, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("write %d did not leave the window", index)
		}
	}
}

func TestBackendAdapterOff(t *testing.T) {
	roles := newFakeRoles(t)
	backend, src := newFakeWindowsBackend(t, roles)
	cfg := ports.BluetoothConfig{Metadata: validMetadata(t), Advertise: true}
	if err := backend.Start(context.Background(), cfg); err != nil {
		t.Fatalf("start: %v", err)
	}
	build := roles.latest()
	if build == nil {
		t.Fatal("no session was built")
	}

	src.setRadioState(RadioStateOff)
	src.fire()
	waitLong(t, "adapter off", func() bool { return backend.State().Adapter == ports.AdapterOff })
	waitLong(t, "session stopped", func() bool { return serverClosed(build.server) })

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := backend.Accept(ctx); !errors.Is(err, platformbluetooth.ErrSession) {
		t.Fatalf("accept after the adapter went off = %v", err)
	}

	src.setRadioState(RadioStateOn)
	src.fire()
	waitLong(t, "adapter on", func() bool { return backend.State().Adapter == ports.AdapterOn })
	if err := backend.Start(context.Background(), cfg); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if roles.count() != 2 {
		t.Fatalf("built %d sessions after the restart, want 2", roles.count())
	}
}

func TestBackendRestart(t *testing.T) {
	roles := newFakeRoles(t)
	backend, _ := newFakeWindowsBackend(t, roles)
	cfg := ports.BluetoothConfig{Metadata: validMetadata(t), Advertise: true}
	for round := range 3 {
		if err := backend.Start(context.Background(), cfg); err != nil {
			t.Fatalf("start %d: %v", round, err)
		}
		if err := backend.Start(context.Background(), cfg); !errors.Is(err, ports.ErrBluetoothBusy) {
			t.Fatalf("second start %d = %v", round, err)
		}
		if err := backend.Stop(); err != nil {
			t.Fatalf("stop %d: %v", round, err)
		}
		if _, err := backend.Accept(context.Background()); !errors.Is(err, platformbluetooth.ErrSession) {
			t.Fatalf("accept after stop %d = %v", round, err)
		}
	}
	if roles.count() != 3 {
		t.Fatalf("built %d sessions, want 3", roles.count())
	}
}

// serverClosed reports whether the fake GATT server ended.
func serverClosed(server *fakeServerPlatform) bool {
	server.mu.Lock()
	defer server.mu.Unlock()
	return server.closed
}

// waitLong waits up to four seconds for a condition.
func waitLong(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition did not hold: %s", what)
}

func TestBackendCounters(t *testing.T) {
	roles := newFakeRoles(t)
	platform, _ := newFakeWindowsPlatform(t, roles)
	radio := platform.radio
	backend := &Backend{
		Backend:  platformbluetooth.New(platform),
		radio:    radio,
		platform: platform,
	}
	t.Cleanup(func() { _ = backend.Close() })

	var out bytes.Buffer
	backend.SetLogger(slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug})))

	cfg := ports.BluetoothConfig{Metadata: validMetadata(t), Advertise: true}
	if err := backend.Start(context.Background(), cfg); err != nil {
		t.Fatalf("start: %v", err)
	}
	build := roles.latest()

	scanCtx, cancelScan := context.WithCancel(context.Background())
	events, err := backend.Scan(scanCtx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	build.client.watcher.emit(advertisement{address: 0x5511, service: true})
	candidate := awaitCandidate(t, events)
	cancelScan()
	awaitScanClosed(t, events)

	central, err := backend.Connect(context.Background(), candidate)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := central.OpenMain(); err != nil {
		t.Fatalf("open central main: %v", err)
	}
	_ = central.Close()

	peripheral := acceptBackend(t, backend, build.server, testRef("device-2", 1), corebt.MinMTU)
	if _, err := peripheral.OpenMain(); err != nil {
		t.Fatalf("open peripheral main: %v", err)
	}
	_ = peripheral.Close()

	waitFor(t, "link counters", func() bool {
		counters := backend.Counters()
		return counters.LinksOpened >= 2 && counters.LinksClosedLocal >= 2
	})
	counters := backend.Counters()
	if counters.ScanCandidates != 1 {
		t.Errorf("scan candidates = %d, want 1", counters.ScanCandidates)
	}
	if counters.MTUBuckets[5] == 0 {
		t.Errorf("no 245..512 MTU bucket: %+v", counters.MTUBuckets)
	}
	if counters.MTUBuckets[0] == 0 {
		t.Errorf("no 20-byte MTU bucket: %+v", counters.MTUBuckets)
	}

	text := strings.ToLower(out.String())
	for _, want := range []string{"bluetooth link opened", "bluetooth link closed", "reason=local"} {
		if !strings.Contains(text, want) {
			t.Errorf("the log lost %q: %s", want, text)
		}
	}
	for _, forbidden := range []string{"5511", "device-2"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("the log carries %q: %s", forbidden, text)
		}
	}
}

// acceptBackend creates one peripheral generation and accepts it through the
// running backend.
func acceptBackend(t *testing.T, backend *Backend, server *fakeServerPlatform, ref clientRef, payload int) ports.BluetoothLink {
	t.Helper()
	report, err := corebt.EncodeMTUReport(payload)
	if err != nil {
		t.Fatalf("encode report: %v", err)
	}
	if outcome := server.raiseWrite(ref, CharacteristicControl, report, 0, false); outcome.status != writeAccepted {
		t.Fatal("the control write was rejected")
	}
	server.raiseSubscribed(ref, true, payload)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	link, err := backend.Accept(ctx)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	return link
}

func TestBackendGoroutineLeak(t *testing.T) {
	roles := newFakeRoles(t)
	backend, _ := newFakeWindowsBackend(t, roles)
	cfg := ports.BluetoothConfig{Metadata: validMetadata(t), Advertise: true}

	if err := backend.Start(context.Background(), cfg); err != nil {
		t.Fatalf("warm-up start: %v", err)
	}
	_ = backend.Stop()
	time.Sleep(200 * time.Millisecond)
	runtime.GC()
	baseline := runtime.NumGoroutine()

	for range 5 {
		if err := backend.Start(context.Background(), cfg); err != nil {
			t.Fatalf("start: %v", err)
		}
		scanCtx, cancel := context.WithCancel(context.Background())
		events, err := backend.Scan(scanCtx)
		if err != nil {
			cancel()
			t.Fatalf("scan: %v", err)
		}
		cancel()
		awaitScanClosed(t, events)
		if err := backend.Stop(); err != nil {
			t.Fatalf("stop: %v", err)
		}
	}
	waitGoroutines(t, baseline, 3*time.Second)
	if got := runtime.NumGoroutine(); got > baseline+5 {
		t.Fatalf("goroutines grew from %d to %d", baseline, got)
	}
}

// waitGoroutines waits until the goroutine count is at most baseline+limit.
func waitGoroutines(t *testing.T, baseline int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		runtime.GC()
		if runtime.NumGoroutine() <= baseline+5 {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}
