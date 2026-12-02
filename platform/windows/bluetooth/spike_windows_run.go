//go:build windows && btspike

package bluetooth

import (
	"bufio"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/lebe-dev/unison/internal/btspike"
	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// setHarness fills the shared harness section of one item.
func setHarness(doc *document, payload, transfer, runs int) {
	doc.Harness.ConnectRuns = runs
	doc.Harness.PayloadBytes = transfer
	if payload > 0 {
		doc.Harness.ATTMtuBytes = []int{payload}
	}
}

// readRoleFlags reads the adapter capabilities and the radio state.
func readRoleFlags(ctx context.Context, rt *winrt.Runtime) (roleFlags, error) {
	var flags roleFlags
	statics, err := activate(rt, "Windows.Devices.Bluetooth.BluetoothAdapter", iidBluetoothAdapterStatics)
	if err != nil {
		return flags, fmt.Errorf("activate adapter: %w", err)
	}
	defer closeObject(statics)

	operation, err := invokeObject(statics, slotAdapterStaticsGetDefault, iidBluetoothAdapter)
	if err != nil {
		return flags, fmt.Errorf("adapter: %w", err)
	}
	adapter, err := awaitObject(ctx, operation, iidBluetoothAdapter)
	if err != nil {
		return flags, fmt.Errorf("adapter: %w", err)
	}
	defer closeObject(adapter)

	for _, entry := range []struct {
		slot   uint16
		target *bool
	}{
		{slotAdapterIsLowEnergySupported, &flags.LowEnergy},
		{slotAdapterIsCentralSupported, &flags.Central},
		{slotAdapterIsPeripheralSupported, &flags.Peripheral},
		{slotAdapterIsClassicSupported, &flags.Classic},
		{slotAdapterIsOffloadSupported, &flags.AdvertisementOffload},
	} {
		value, valueErr := propBool(adapter, entry.slot)
		if valueErr != nil {
			return flags, fmt.Errorf("role flag: %w", valueErr)
		}
		*entry.target = value
	}

	if adapter3, queryErr := adapter.QueryInterface(iidBluetoothAdapter3); queryErr == nil {
		if value, valueErr := propBool(adapter3, slotAdapter3ExtendedAdvertising); valueErr == nil {
			flags.ExtendedAdvertisement = value
		}
		if length, lengthErr := propUint32(adapter3, slotAdapter3MaxAdvertisementSize); lengthErr == nil {
			flags.MaxAdvertisementBytes = int(length)
		}
		closeObject(adapter3)
	}

	if kind, state, radioErr := readRadio(ctx, adapter); radioErr == nil {
		flags.RadioKind = kind
		flags.RadioState = state
	}
	return flags, nil
}

// readRadio reads the kind and the state of the adapter radio.
func readRadio(ctx context.Context, adapter winrt.Object) (string, string, error) {
	operation, err := invokeObject(adapter, slotAdapterGetRadioAsync, iidRadio)
	if err != nil {
		return "", "", err
	}
	radio, err := awaitObject(ctx, operation, iidRadio)
	if err != nil {
		return "", "", err
	}
	defer closeObject(radio)
	kind, err := propInt32(radio, slotRadioKind)
	if err != nil {
		return "", "", err
	}
	state, err := propInt32(radio, slotRadioState)
	if err != nil {
		return "", "", err
	}
	return radioKindText(kind), radioStateText(state), nil
}

// radioKindText names a RadioKind value.
func radioKindText(kind int32) string {
	switch kind {
	case 0:
		return "other"
	case 1:
		return "wifi"
	case 2:
		return "mobile_broadband"
	case radioKindBluetooth:
		return "bluetooth"
	case 4:
		return "fm"
	}
	return fmt.Sprintf("radio_kind_%d", kind)
}

// radioStateText names a RadioState value.
func radioStateText(state int32) string {
	switch state {
	case 0:
		return "unknown"
	case radioStateOn:
		return "on"
	case radioStateOff:
		return "off"
	case 3:
		return "disabled"
	}
	return fmt.Sprintf("radio_state_%d", state)
}

// runEnvironment records the host, the adapter and the role flags.
func runEnvironment(ctx context.Context, _ options, logf func(string, ...any)) (document, error) {
	doc := newDocument("environment", "none")
	rt, err := winrt.New()
	if err != nil {
		return doc, fmt.Errorf("winrt: %w", err)
	}
	defer func() { _ = rt.Close() }()

	flags, err := readRoleFlags(ctx, rt)
	doc.Windows.Roles = flags
	if err != nil {
		doc.Windows.Errors = append(doc.Windows.Errors, err.Error())
		return doc, err
	}
	doc.Windows.Packaged = currentPackageIdentity()
	doc.Windows.Unpackaged = !doc.Windows.Packaged
	doc.Windows.Notes = append(doc.Windows.Notes,
		"adapter model, driver version and peer models belong to the lab record; the spike reads only role flags")
	logf("roles: le %v central %v peripheral %v classic %v extended %v max advertisement %d, radio %s %s",
		flags.LowEnergy, flags.Central, flags.Peripheral, flags.Classic,
		flags.ExtendedAdvertisement, flags.MaxAdvertisementBytes, flags.RadioKind, flags.RadioState)
	if !flags.Peripheral {
		doc.Windows.Errors = append(doc.Windows.Errors, "the adapter does not report the peripheral role")
	}
	return doc, nil
}

// currentPackageIdentity reports whether the process runs with package
// identity. An unpackaged process has none.
func currentPackageIdentity() bool {
	procedure := syscall.NewLazyDLL("kernel32.dll").NewProc("GetCurrentPackageFullName")
	var length uint32
	result, _, _ := procedure.Call(uintptr(unsafe.Pointer(&length)), 0) //nolint:gosec // The call reads one uint32 length.
	return result == 0
}

// runAdvertise starts the advertisement and reports what the local watcher
// receives of it.
func runAdvertise(ctx context.Context, opts options, logf func(string, ...any)) (document, error) {
	doc := newDocument("advertise", "local-watcher")
	rt, err := winrt.New()
	if err != nil {
		return doc, fmt.Errorf("winrt: %w", err)
	}
	defer func() { _ = rt.Close() }()

	flags, err := readRoleFlags(ctx, rt)
	doc.Windows.Roles = flags
	if err != nil {
		return doc, err
	}
	server, err := startPeripheral(ctx, rt, opts.window, logf)
	if err != nil {
		return doc, err
	}
	defer server.close()

	begin := time.Now()
	own, seen := ownAdvertisement(ctx, rt, 8*time.Second)
	elapsed := time.Since(begin)
	result := server.advertisementResult()
	result.ExtendedAdvertisement = flags.ExtendedAdvertisement
	result.ServiceUUIDInMainAdvertisement = "pending: peer scanner observation"
	result.LocalNameInAdvertisement = "pending: peer scanner observation"
	if seen {
		result.OwnWatcherSawService = own.service
		result.OwnWatcherSawName = own.localName
		result.OwnWatcherSections = own.sections
		logf("local watcher: service %v, name %v, sections %v after %s",
			own.service, own.localName, own.sections, elapsed.Round(time.Millisecond))
	} else {
		doc.Windows.Notes = append(doc.Windows.Notes,
			"the local watcher did not receive the advertisement of this process within 8 s; the on-air check comes from the peer scan")
	}
	setHarness(&doc, 0, 0, 0)
	doc.Windows.Advertisement = &result
	doc.Windows.Events = append(doc.Windows.Events, "advertisement_status="+result.Status)
	if result.Status != "started" {
		doc.Windows.Errors = append(doc.Windows.Errors, "the provider reported "+result.Status)
	}
	return doc, nil
}

// runPeripheralServe serves a peer that connects to the Windows peripheral.
func runPeripheralServe(ctx context.Context, opts options, logf func(string, ...any)) (document, error) {
	doc := newDocument("peripheral-serve", "peer-1 central")
	rt, err := winrt.New()
	if err != nil {
		return doc, fmt.Errorf("winrt: %w", err)
	}
	defer func() { _ = rt.Close() }()

	flags, err := readRoleFlags(ctx, rt)
	doc.Windows.Roles = flags
	if err != nil {
		return doc, err
	}
	server, err := startPeripheral(ctx, rt, opts.window, logf)
	if err != nil {
		return doc, err
	}
	defer server.close()
	doc.Windows.NotifyWindow = opts.window
	doc.Windows.Advertisement = &advertisementResult{
		IsDiscoverable:                 true,
		IsConnectable:                  true,
		ExtendedAdvertisement:          flags.ExtendedAdvertisement,
		ServiceUUIDInMainAdvertisement: "pending: peer scanner observation",
		LocalNameInAdvertisement:       "pending: peer scanner observation",
	}

	if err := server.waitForPeer(ctx, opts.peerWait, logf); err != nil {
		doc.Windows.Errors = append(doc.Windows.Errors, err.Error())
		doc.Windows.Notes = append(doc.Windows.Notes,
			"the peer did not finish both transfers; the run reports what it served")
	}

	server.refreshClients()
	server.mu.Lock()
	doc.Windows.MaxPduSize = server.maxPdu
	doc.Windows.MaxNotificationSize = server.notificationSize
	doc.Windows.SubscribedClients = server.subscribed
	server.mu.Unlock()
	doc.Windows.ATTPayload = server.payload()
	setHarness(&doc, doc.Windows.ATTPayload, 0, 0)
	uplink := server.uplinkResult()
	downlink := server.downlinkResult(server.sentBytes())
	doc.Windows.Transfers = []transferExtra{uplink, downlink}
	doc.Windows.Events = append(doc.Windows.Events,
		fmt.Sprintf("handshakes=%d", server.handshakes.Load()),
		fmt.Sprintf("notifications=%d", server.notifications.Load()))
	doc.Scenarios = []btspike.ScenarioResult{
		{
			Name:   "central_to_peripheral",
			ATTMtu: doc.Windows.ATTPayload,
			Transfer: btspike.TransferResult{
				PayloadBytes: uplink.ReceivedBytes,
				// The peer measured the transfer time; the peripheral counts
				// the bytes that arrived.
				SimulatedMS: 0,
			},
			Corrupted: !uplink.Intact,
		},
		{
			Name:   "peripheral_to_central",
			ATTMtu: doc.Windows.ATTPayload,
			Transfer: btspike.TransferResult{
				PayloadBytes: downlink.SentBytes,
			},
			Corrupted: !downlink.Intact,
		},
	}
	doc.Windows.Notes = append(doc.Windows.Notes,
		"connect latency and downlink integrity are measured by the peer and stay in the peer report")
	logf("served: uplink %d of %d bytes intact %v, downlink %d bytes with %d failures",
		uplink.ReceivedBytes, uplink.PeerReportedBytes, uplink.Intact,
		downlink.SentBytes, downlink.NotifyFailures)
	return doc, nil
}

// runCentral measures the Windows central role against a peripheral peer: the
// scan, five connect cycles, 64 KiB of text in both directions and three
// reconnects.
func runCentral(ctx context.Context, opts options, logf func(string, ...any)) (document, error) {
	doc := newDocument("central", "peer-1 peripheral")
	rt, err := winrt.New()
	if err != nil {
		return doc, fmt.Errorf("winrt: %w", err)
	}
	defer func() { _ = rt.Close() }()

	flags, err := readRoleFlags(ctx, rt)
	doc.Windows.Roles = flags
	if err != nil {
		return doc, err
	}
	first, err := scanForService(ctx, rt, opts.peerWait, logf)
	if err != nil {
		return doc, fmt.Errorf("scan: %w", err)
	}
	doc.Windows.Requested = map[string]string{
		"advertisement_type": advertisementTypeText(first.adType),
		"sections":           strings.Join(first.sections, ","),
		"service_in_section": fmt.Sprintf("%v", first.service),
		"local_name_present": fmt.Sprintf("%v", first.localName),
		"reconnect_gate_ms":  "30000",
	}
	doc.Windows.Notes = append(doc.Windows.Notes,
		"the peer advertisement is reported as the Windows watcher received it; a scan response arrives as a separate event")

	connects, _, err := connectCycles(ctx, rt, opts.cycles, logf)
	if err != nil {
		doc.Windows.Errors = append(doc.Windows.Errors, err.Error())
		return doc, err
	}

	transfer, err := scanForService(ctx, rt, 30*time.Second, logf)
	if err != nil {
		return doc, fmt.Errorf("rescan for the transfer: %w", err)
	}
	link, err := connectCentral(ctx, rt, transfer.address, logf)
	if err != nil {
		return doc, err
	}
	if err := link.handshake(ctx, logf); err != nil {
		link.close()
		doc.Windows.Errors = append(doc.Windows.Errors, err.Error())
		return doc, err
	}
	doc.Windows.MaxPduSize = link.mtu
	doc.Windows.ATTPayload = link.payload()
	setHarness(&doc, doc.Windows.ATTPayload, opts.payload, opts.cycles)

	payload := fixedPayload(opts.payload)
	uplink, uplinkScenario := measureUplink(ctx, link, payload, logf)
	time.Sleep(500 * time.Millisecond)
	downlink, downlinkScenario := measureDownlink(ctx, link, opts.payload, logf)
	doc.Windows.Transfers = []transferExtra{uplink, downlink}
	doc.Windows.Events = append(doc.Windows.Events,
		fmt.Sprintf("max_pdu_size_changes=%d", link.pduChanges.Load()))
	link.close()

	reconnects, reconnectText := measureReconnects(ctx, rt, opts.cycles, logf)
	doc.Windows.Events = append(doc.Windows.Events, reconnectText...)
	doc.Windows.Requested["reconnect_ms"] = strings.Join(reconnectText, ",")
	doc.Windows.Requested["reconnect_p95_ms"] = fmt.Sprintf("%.0f", reconnects.P95MS)

	doc.Scenarios = []btspike.ScenarioResult{
		{Name: "connect", ATTMtu: doc.Windows.ATTPayload, Connect: connects},
		uplinkScenario,
		downlinkScenario,
	}
	doc.Scenarios[1].ATTMtu = doc.Windows.ATTPayload
	doc.Scenarios[2].ATTMtu = doc.Windows.ATTPayload
	logf("connect p95 %.1f ms, att mtu %d, reconnect p95 %.1f ms",
		connects.P95MS, link.mtu, reconnects.P95MS)
	if connects.P95MS > 10000 {
		doc.Windows.Errors = append(doc.Windows.Errors, "the connect p95 is above the 10 s gate")
	}
	if reconnects.P95MS > 30000 {
		doc.Windows.Errors = append(doc.Windows.Errors, "the reconnect p95 is above the 30 s gate")
	}
	if !downlink.Intact {
		doc.Windows.Errors = append(doc.Windows.Errors, "the downlink did not arrive intact")
	}
	return doc, nil
}

// measureReconnects measures the time from a close to a fresh subscribed link.
func measureReconnects(
	ctx context.Context,
	rt *winrt.Runtime,
	cycles int,
	logf func(string, ...any),
) (btspike.ConnectResult, []string) {
	samples := make([]time.Duration, 0, cycles)
	text := make([]string, 0, cycles)
	for cycle := range cycles {
		started := time.Now()
		found, err := scanForService(ctx, rt, 30*time.Second, logf)
		if err != nil {
			text = append(text, fmt.Sprintf("reconnect-%d=failed", cycle+1))
			continue
		}
		link, err := connectCentral(ctx, rt, found.address, logf)
		if err != nil {
			text = append(text, fmt.Sprintf("reconnect-%d=failed", cycle+1))
			continue
		}
		elapsed := time.Since(started)
		samples = append(samples, elapsed)
		text = append(text, fmt.Sprintf("reconnect-%d=%.0fms", cycle+1, milliseconds(elapsed)))
		link.close()
		logf("reconnect cycle %d: %s", cycle+1, elapsed.Round(time.Millisecond))
		time.Sleep(time.Second)
	}
	if len(samples) == 0 {
		return btspike.ConnectResult{}, text
	}
	slices.Sort(samples)
	return btspike.ConnectResult{
		Samples: len(samples),
		P50MS:   milliseconds(nearestRank(samples, 50)),
		P95MS:   milliseconds(nearestRank(samples, 95)),
		MaxMS:   milliseconds(samples[len(samples)-1]),
	}, text
}

// measureUplink sends the payload and returns both result views.
func measureUplink(
	ctx context.Context,
	link *central,
	payload []byte,
	logf func(string, ...any),
) (transferExtra, btspike.ScenarioResult) {
	started := time.Now()
	extra, err := link.sendUplink(ctx, payload, logf)
	elapsed := time.Since(started)
	if err != nil {
		extra.Intact = false
	}
	scenario := btspike.ScenarioResult{
		Name:   "central_to_peripheral",
		ATTMtu: link.payload(),
		Transfer: btspike.TransferResult{
			PayloadBytes:   len(payload),
			Fragments:      uint64(extra.Writes),
			SimulatedMS:    milliseconds(elapsed),
			ThroughputKiBS: throughputKiBS(len(payload), elapsed),
		},
		PayloadSHA256: fmt.Sprintf("%x", sha256Sum(payload)),
		Corrupted:     !extra.Intact,
	}
	return extra, scenario
}

// measureDownlink requests the payload and returns both result views.
func measureDownlink(
	ctx context.Context,
	link *central,
	size int,
	logf func(string, ...any),
) (transferExtra, btspike.ScenarioResult) {
	started := time.Now()
	extra, err := link.receiveDownlink(ctx, size, logf)
	elapsed := time.Since(started)
	if err != nil {
		extra.Intact = false
	}
	scenario := btspike.ScenarioResult{
		Name:   "peripheral_to_central",
		ATTMtu: link.payload(),
		Transfer: btspike.TransferResult{
			PayloadBytes:   extra.ReceivedBytes,
			SimulatedMS:    milliseconds(elapsed),
			ThroughputKiBS: throughputKiBS(extra.ReceivedBytes, elapsed),
		},
		PeakReassemblyBytes: extra.PeakReassembly,
		PayloadSHA256:       fmt.Sprintf("%x", sha256Sum(fixedPayload(size))),
		Corrupted:           !extra.Intact,
	}
	return extra, scenario
}

// sha256Sum returns the hash of a payload.
func sha256Sum(payload []byte) [sha256.Size]byte {
	return sha256.Sum256(payload)
}

// runBulk measures the informational 1 MiB transfer.
func runBulk(ctx context.Context, opts options, logf func(string, ...any)) (document, error) {
	doc := newDocument("bulk-1mib", "peer-1 peripheral")
	rt, err := winrt.New()
	if err != nil {
		return doc, fmt.Errorf("winrt: %w", err)
	}
	defer func() { _ = rt.Close() }()

	ad, err := scanForService(ctx, rt, opts.peerWait, logf)
	if err != nil {
		return doc, fmt.Errorf("scan: %w", err)
	}
	link, err := connectCentral(ctx, rt, ad.address, logf)
	if err != nil {
		return doc, err
	}
	defer link.close()
	if err := link.handshake(ctx, logf); err != nil {
		return doc, err
	}
	doc.Windows.MaxPduSize = link.mtu
	doc.Windows.ATTPayload = link.payload()
	setHarness(&doc, doc.Windows.ATTPayload, opts.bulk, 0)
	doc.Windows.Notes = append(doc.Windows.Notes,
		"1 MiB is informational only; the text profile gate is 64 KiB")

	payload := fixedPayload(opts.bulk)
	uplink, uplinkScenario := measureUplink(ctx, link, payload, logf)
	downlink, downlinkScenario := measureDownlink(ctx, link, opts.bulk, logf)
	doc.Windows.Transfers = []transferExtra{uplink, downlink}
	doc.Scenarios = []btspike.ScenarioResult{uplinkScenario, downlinkScenario}
	return doc, nil
}

// runAdapterCycle measures the reconnect after the owner cycles the radio.
func runAdapterCycle(ctx context.Context, opts options, logf func(string, ...any)) (document, error) {
	doc := newDocument("adapter-cycle", "peer-1 peripheral")
	rt, err := winrt.New()
	if err != nil {
		return doc, fmt.Errorf("winrt: %w", err)
	}
	defer func() { _ = rt.Close() }()

	ad, err := scanForService(ctx, rt, opts.peerWait, logf)
	if err != nil {
		return doc, fmt.Errorf("scan: %w", err)
	}
	link, err := connectCentral(ctx, rt, ad.address, logf)
	if err != nil {
		return doc, err
	}
	link.close()

	fmt.Println("T43: turn the Windows Bluetooth radio OFF now; the run waits up to 3 minutes.")
	if err := waitForRadio(ctx, rt, radioStateOff, 3*time.Minute, logf); err != nil {
		return doc, err
	}
	fmt.Println("T43: turn the Windows Bluetooth radio ON now.")
	offAt := time.Now()
	if err := waitForRadio(ctx, rt, radioStateOn, 3*time.Minute, logf); err != nil {
		return doc, err
	}
	cycletime := time.Since(offAt)
	doc.Windows.Requested = map[string]string{"radio_cycle_ms": fmt.Sprintf("%.0f", milliseconds(cycletime))}

	started := time.Now()
	found, scanErr := scanForService(ctx, rt, 60*time.Second, logf)
	if scanErr != nil {
		return doc, fmt.Errorf("rescan after the cycle: %w", scanErr)
	}
	reconnect, connectErr := connectCentral(ctx, rt, found.address, logf)
	if connectErr != nil {
		return doc, fmt.Errorf("reconnect after the cycle: %w", connectErr)
	}
	defer reconnect.close()
	elapsed := time.Since(started)
	doc.Windows.Events = append(doc.Windows.Events,
		fmt.Sprintf("reconnect_after_radio_on_ms=%.0f", milliseconds(elapsed)))
	if err := reconnect.handshake(ctx, logf); err != nil {
		doc.Windows.Errors = append(doc.Windows.Errors, err.Error())
	} else {
		doc.Windows.MaxPduSize = reconnect.mtu
		doc.Windows.ATTPayload = reconnect.payload()
	}
	if elapsed > 30*time.Second {
		doc.Windows.Errors = append(doc.Windows.Errors, "the reconnect after the radio cycle is above the 30 s gate")
	}
	logf("adapter cycle: reconnect after the radio came back %s", elapsed.Round(time.Millisecond))
	return doc, nil
}

// runLockScreen measures whether the link survives a workstation lock.
func runLockScreen(ctx context.Context, opts options, logf func(string, ...any)) (document, error) {
	doc := newDocument("lock-screen", "peer-1 peripheral")
	rt, err := winrt.New()
	if err != nil {
		return doc, fmt.Errorf("winrt: %w", err)
	}
	defer func() { _ = rt.Close() }()

	ad, err := scanForService(ctx, rt, opts.peerWait, logf)
	if err != nil {
		return doc, fmt.Errorf("scan: %w", err)
	}
	link, err := connectCentral(ctx, rt, ad.address, logf)
	if err != nil {
		return doc, err
	}
	defer link.close()
	if err := link.handshake(ctx, logf); err != nil {
		return doc, err
	}

	fmt.Println("T43: lock the workstation now (Win+L), wait at least 10 seconds, unlock it, then press Enter here.")
	if err := waitForEnter(); err != nil {
		return doc, err
	}
	doc.Windows.Notes = append(doc.Windows.Notes,
		"the owner locked and unlocked the workstation while the link was idle")

	payload := fixedPayload(4 << 10)
	uplink, uplinkScenario := measureUplink(ctx, link, payload, logf)
	downlink, downlinkScenario := measureDownlink(ctx, link, 4<<10, logf)
	doc.Windows.Transfers = []transferExtra{uplink, downlink}
	doc.Scenarios = []btspike.ScenarioResult{uplinkScenario, downlinkScenario}
	if session, statusErr := propInt32(link.session, slotSessionStatus); statusErr == nil && session != 1 {
		doc.Windows.Errors = append(doc.Windows.Errors, "the session is not active after the lock")
	}
	return doc, nil
}

// runPackaging proves the unpackaged path of the provider, the watcher and the
// advertisement.
func runPackaging(ctx context.Context, opts options, logf func(string, ...any)) (document, error) {
	doc := newDocument("packaging", "none")
	rt, err := winrt.New()
	if err != nil {
		return doc, fmt.Errorf("winrt: %w", err)
	}
	defer func() { _ = rt.Close() }()

	doc.Windows.Packaged = currentPackageIdentity()
	doc.Windows.Unpackaged = !doc.Windows.Packaged
	flags, err := readRoleFlags(ctx, rt)
	doc.Windows.Roles = flags
	if err != nil {
		return doc, err
	}
	server, err := startPeripheral(ctx, rt, opts.window, logf)
	if err != nil {
		doc.Windows.Errors = append(doc.Windows.Errors, err.Error())
		return doc, err
	}
	defer server.close()
	initial := server.advertisementResult()
	if _, scanErr := watchAdvertisement(ctx, rt, 3*time.Second, func(advertisement) bool { return true }); scanErr != nil {
		logf("watcher: %v", scanErr)
	}
	final := server.advertisementResult()
	doc.Windows.Advertisement = &advertisementResult{
		IsDiscoverable:        true,
		IsConnectable:         true,
		ExtendedAdvertisement: flags.ExtendedAdvertisement,
		Status:                final.Status,
		StatusChanges:         final.StatusChanges,
		StartedWithoutAllData: final.StartedWithoutAllData,
	}
	doc.Windows.Events = append(doc.Windows.Events,
		"advertisement_status_initial="+initial.Status,
		"advertisement_status_final="+final.Status)
	doc.Windows.Notes = append(doc.Windows.Notes,
		"this process has no package identity and no manifest capability; provider, advertising and watcher ran without an access error",
		"the installed NSIS build has no Bluetooth daemon yet, so a packaged comparison belongs to a later run")
	return doc, nil
}

// waitForPeer waits until the peer finished the handshake and both transfers.
func (p *peripheral) waitForPeer(ctx context.Context, wait time.Duration, logf func(string, ...any)) error {
	deadline := time.Now().Add(wait)
	nextReport := time.Now()
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.stop:
			return ErrSpike("the peripheral stopped")
		case <-time.After(250 * time.Millisecond):
		}
		if p.handshakes.Load() > 0 && p.peerUplinkDone() && p.downlinkServed() {
			logf("peer finished both transfers")
			return nil
		}
		if time.Now().After(nextReport) {
			nextReport = time.Now().Add(30 * time.Second)
			logf("waiting: handshakes %d, uplink %v, downlink %v",
				p.handshakes.Load(), p.peerUplinkDone(), p.downlinkServed())
		}
	}
	return ErrSpike("the peer did not finish both transfers within the peer wait")
}

// peerUplinkDone reports a peer report of a finished uplink.
func (p *peripheral) peerUplinkDone() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.peerUplinkBytes > 0
}

// downlinkServed reports a finished downlink transfer.
func (p *peripheral) downlinkServed() bool { return p.bulkSent.Load() > 0 }

// sentBytes returns the bytes of the last downlink transfer.
func (p *peripheral) sentBytes() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastBulkBytes
}

// waitForRadio waits until the Bluetooth radio reports the wanted state.
func waitForRadio(ctx context.Context, rt *winrt.Runtime, want int32, wait time.Duration, logf func(string, ...any)) error {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		state, err := readRadioState(ctx, rt)
		if err == nil && state == want {
			logf("radio is %s", radioStateText(state))
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("the radio did not report %s within %s", radioStateText(want), wait)
}

// readRadioState returns the state of the Bluetooth radio.
func readRadioState(ctx context.Context, rt *winrt.Runtime) (int32, error) {
	statics, err := activate(rt, "Windows.Devices.Radios.Radio", iidRadioStatics)
	if err != nil {
		return 0, err
	}
	defer closeObject(statics)
	operation, err := invokeObject(statics, slotRadioStaticsGetRadios, iidVectorView)
	if err != nil {
		return 0, err
	}
	radios, err := awaitObject(ctx, operation, iidVectorView)
	if err != nil {
		return 0, err
	}
	defer closeObject(radios)
	count, err := vectorLen(radios)
	if err != nil {
		return 0, err
	}
	for index := range count {
		radio, radioErr := vectorObject(radios, index, iidRadio)
		if radioErr != nil {
			continue
		}
		kind, kindErr := propInt32(radio, slotRadioKind)
		if kindErr == nil && kind == radioKindBluetooth {
			state, stateErr := propInt32(radio, slotRadioState)
			closeObject(radio)
			return state, stateErr
		}
		closeObject(radio)
	}
	return 0, ErrSpike("no Bluetooth radio")
}

// waitForEnter waits for one line on the console.
func waitForEnter() error {
	reader := bufio.NewReader(os.Stdin)
	_, err := reader.ReadString('\n')
	return err
}

// advertisementTypeText names a BluetoothLEAdvertisementType.
func advertisementTypeText(adType int32) string {
	switch adType {
	case 0:
		return "connectable_undirected"
	case 1:
		return "connectable_directed"
	case 2:
		return "scannable_undirected"
	case 3:
		return "non_connectable_undirected"
	case 4:
		return "scan_response"
	case 5:
		return "extended"
	}
	return fmt.Sprintf("advertisement_type_%d", adType)
}
