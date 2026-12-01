//go:build windows && btspike

// Package bluetooth provides the Windows bearer of the Bluetooth spike: a GATT
// server through GattServiceProvider, a GATT client through BluetoothLEDevice
// and discovery through BluetoothLEAdvertisementWatcher.
//
// The spike speaks the control and fragment contract of the shared harness, so
// a Windows run interoperates with the macOS and Android spikes in either
// role. Every gate item is one test case that writes one small result file.
package bluetooth

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/internal/btspike"
	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// Control opcodes of the shared spike contract.
const (
	controlHello     = 0x01
	controlHelloAck  = 0x81
	controlStartBulk = 0x02
	controlBulkDone  = 0x03
	controlBulkReply = 0x82
	controlMTUReport = 0x04
)

// Sizes of the shared spike contract.
const (
	// helloAckBytes is the answer to the handshake probe.
	helloAckBytes = 7
	// mtuReportBytes is the ATT payload report of the central.
	mtuReportBytes = 3
	// bulkReportBytes is the opcode, the counters and the hash.
	bulkReportBytes = 1 + 4 + 4 + 4 + sha256.Size
)

// Limits of one spike run.
const (
	// writeTimeout bounds one write or notification that waits for the stack.
	writeTimeout = 20 * time.Second
	// inboundLimit bounds the fragments waiting for the reader of one side.
	inboundLimit = 64
	// defaultWindow is the notification window of the peripheral. The gate is
	// measured at 2, 4 and 8.
	defaultWindow = 2
)

// GATT service and characteristics of the shared spike contract. The values
// match the project UUIDs of core/bluetooth, which the btspike build does not
// export.
var (
	serviceUUID  = mustGUID("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a01")
	metadataUUID = mustGUID("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a02")
	uplinkUUID   = mustGUID("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a03")
	downlinkUUID = mustGUID("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a04")
	controlUUID  = mustGUID("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a05")
)

// ErrNoPeer reports that the peer did not appear within the peer wait.
var ErrNoPeer = ErrSpike("windows/bluetooth: no peer")

// ErrSpike reports a spike run that could not measure its item. The text names
// the failing step; it never carries an address, a device name or a payload.
type ErrSpike string

// Error returns the message of the failure.
func (e ErrSpike) Error() string { return string(e) }

// options holds the parameters of one spike run.
type options struct {
	// resultDir receives one file per item.
	resultDir string
	// window is the notification window of the peripheral.
	window int
	// payload is the size of the measured transfer.
	payload int
	// peerWait bounds how long the run waits for the peer.
	peerWait time.Duration
	// cycles is the number of connect cycles of the reconnect item.
	cycles int
	// bulk is the size of the informational 1 MiB transfer.
	bulk int
}

// loadOptions reads the run parameters from the environment.
func loadOptions() options {
	return options{
		resultDir: envText("BTSPIKE_RESULT_DIR", "t43-results"),
		window:    envInt("BTSPIKE_WINDOW", defaultWindow),
		payload:   envInt("BTSPIKE_PAYLOAD", 64<<10),
		bulk:      envInt("BTSPIKE_BULK", 1<<20),
		cycles:    envInt("BTSPIKE_CYCLES", 5),
		peerWait:  envDuration("BTSPIKE_PEER_WAIT", 5*time.Minute),
	}
}

// envText returns a string from the environment or a default.
func envText(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

// envInt returns a positive integer from the environment or a default.
func envInt(name string, fallback int) int {
	value, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

// envDuration returns a duration from the environment or a default.
func envDuration(name string, fallback time.Duration) time.Duration {
	value, err := time.ParseDuration(strings.TrimSpace(os.Getenv(name)))
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

// document is one result file: the shared result schema with the Windows
// fields of the item.
type document struct {
	btspike.Report
	// Item is the gate item of the file.
	Item string `json:"item"`
	// Windows holds the fields that only the Windows bearer reports.
	Windows windowsReport `json:"windows"`
}

// windowsReport holds the Windows fields of one item.
type windowsReport struct {
	// OSBuild is the build number of the host.
	OSBuild string `json:"os_build"`
	// OSProduct is the product name from the registry.
	OSProduct string `json:"os_product"`
	// OSArch is the processor architecture of the host.
	OSArch string `json:"os_arch"`
	// Unpackaged reports a process without package identity.
	Unpackaged bool `json:"unpackaged"`
	// Packaged reports a process with package identity.
	Packaged bool `json:"packaged"`
	// Peer labels the peer of the run, for example peer-1.
	Peer string `json:"peer"`
	// Roles holds the role flags of the adapter.
	Roles roleFlags `json:"roles"`
	// MaxPduSize is the ATT MTU that the session reported, or zero when the
	// item did not read it.
	MaxPduSize int `json:"att_max_pdu_size,omitempty"`
	// ATTPayload is the fragment size the link carried, MTU minus 3.
	ATTPayload int `json:"att_payload_bytes,omitempty"`
	// MaxNotificationSize is the largest notification each subscribed client
	// accepts.
	MaxNotificationSize []int `json:"max_notification_size,omitempty"`
	// NotifyWindow is the notification window of the peripheral.
	NotifyWindow int `json:"notification_window,omitempty"`
	// SubscribedClients is the number of clients of the peripheral.
	SubscribedClients int `json:"subscribed_clients,omitempty"`
	// Advertisement holds the advertisement result of the peripheral.
	Advertisement *advertisementResult `json:"advertisement,omitempty"`
	// Transfers holds the counters that the shared scenario does not carry.
	Transfers []transferExtra `json:"transfers,omitempty"`
	// Requested holds the values that the item asked the OS for.
	Requested map[string]string `json:"requested,omitempty"`
	// Events lists the WinRT events that the item observed.
	Events []string `json:"events,omitempty"`
	// Errors lists the failures that the run recorded without stopping.
	Errors []string `json:"errors,omitempty"`
	// Notes explains what the run could not measure.
	Notes []string `json:"notes,omitempty"`
}

// roleFlags holds the role flags of the adapter.
type roleFlags struct {
	LowEnergy             bool   `json:"low_energy"`
	Central               bool   `json:"central"`
	Peripheral            bool   `json:"peripheral"`
	Classic               bool   `json:"classic"`
	AdvertisementOffload  bool   `json:"advertisement_offload"`
	ExtendedAdvertisement bool   `json:"extended_advertising"`
	MaxAdvertisementBytes int    `json:"max_advertisement_bytes"`
	RadioKind             string `json:"radio_kind,omitempty"`
	RadioState            string `json:"radio_state,omitempty"`
}

// advertisementResult holds what the peripheral asked the OS for and what the
// local watcher saw of the advertisement.
type advertisementResult struct {
	// IsDiscoverable and IsConnectable are the parameters of the provider.
	IsDiscoverable bool `json:"is_discoverable"`
	IsConnectable  bool `json:"is_connectable"`
	// ExtendedAdvertisement reports whether the bound API exposes an extended
	// advertisement switch. GattServiceProviderAdvertisingParameters has no
	// such property, so the spike records the capability of the adapter only.
	ExtendedAdvertisement bool `json:"extended_advertisement_api"`
	// Status is the advertisement status of the provider.
	Status string `json:"status"`
	// StatusChanges is the number of advertisement status events.
	StatusChanges int `json:"status_changes"`
	// StartedWithoutAllData reports that the stack dropped advertising data
	// for space.
	StartedWithoutAllData bool `json:"started_without_all_data"`
	// OwnWatcherSawService reports that the local watcher received the
	// service UUID of this process.
	OwnWatcherSawService bool `json:"own_watcher_saw_service"`
	// OwnWatcherSawName reports that the local watcher received a local name.
	OwnWatcherSawName bool `json:"own_watcher_saw_name"`
	// OwnWatcherSections lists the advertisement data types that the local
	// watcher received, in hexadecimal.
	OwnWatcherSections []string `json:"own_watcher_sections,omitempty"`
	// ServiceUUIDInMainAdvertisement is the owner observation from the peer
	// scanner. It stays pending until the runbook step fills it.
	ServiceUUIDInMainAdvertisement string `json:"service_uuid_in_main_advertisement"`
	// LocalNameInAdvertisement is the owner observation from the peer scanner.
	LocalNameInAdvertisement string `json:"local_name_in_advertisement"`
}

// transferExtra holds the counters of one measured transfer.
type transferExtra struct {
	// Direction is central_to_peripheral or peripheral_to_central.
	Direction string `json:"direction"`
	// SentBytes and ReceivedBytes are the two sides of the measurement.
	SentBytes     int `json:"sent_bytes"`
	ReceivedBytes int `json:"received_bytes"`
	// Notifications counts the notifications of the peripheral, and
	// NotifyFailures the ones the stack reported as failed.
	Notifications  int `json:"notifications"`
	NotifyFailures int `json:"notify_failures"`
	// Writes counts the fragments the central wrote and WriteFailures the ones
	// the stack rejected.
	Writes        int `json:"writes"`
	WriteFailures int `json:"write_failures"`
	// Intact reports a transfer whose bytes and hash match.
	Intact bool `json:"intact"`
	// PeerReportedBytes is the byte count that the peer reported over the
	// control characteristic.
	PeerReportedBytes int `json:"peer_reported_bytes"`
	// PeakReassembly is the largest payload memory of the incomplete
	// datagrams of the receiver.
	PeakReassembly int `json:"peak_reassembly_bytes,omitempty"`
}

// newDocument returns a document with the environment of the host.
func newDocument(item, peer string) document {
	build, product := osVersion()
	packaged := currentPackageIdentity()
	return document{
		Report: btspike.Report{
			Schema:      btspike.SchemaVersion,
			Harness:     harnessInfo(),
			Environment: environment(),
		},
		Item: item,
		Windows: windowsReport{
			OSBuild:    build,
			OSProduct:  product,
			OSArch:     runtime.GOARCH,
			Unpackaged: !packaged,
			Packaged:   packaged,
			Peer:       peer,
		},
	}
}

// harnessInfo returns the frozen parameters of the shared scenario.
func harnessInfo() btspike.HarnessInfo {
	return btspike.HarnessInfo{
		Simulated:           false,
		ATTMtuBytes:         nil,
		ConnectRuns:         0,
		PayloadBytes:        0,
		TwoPeerPayloadBytes: 0,
		Limits: btspike.LimitsInfo{
			MaxDatagramBytes:      corebt.MaxDatagramSize,
			MaxFragmentBatchBytes: corebt.MaxFragmentBatchBytes,
			FragmentHeaderBytes:   corebt.HeaderSize,
			MaxInFlightDatagrams:  corebt.DefaultMaxDatagrams,
			ReassemblyBytes:       corebt.DefaultMaxBytes,
			ReassemblyTimeoutMS:   milliseconds(corebt.DefaultReassemblyTimeout),
		},
	}
}

// environment describes the toolchain of the run.
func environment() btspike.Environment {
	return btspike.Environment{
		GoVersion: runtime.Version(),
		GOOS:      runtime.GOOS,
		GOARCH:    runtime.GOARCH,
		QUICGo:    "not used by the Windows spike",
	}
}

// osVersion returns the build and the product name of the host.
func osVersion() (string, string) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return "unknown", "unknown"
	}
	defer func() { _ = key.Close() }()

	build, _, err := key.GetStringValue("CurrentBuildNumber")
	if err != nil {
		build = "unknown"
	}
	if revision, _, revisionErr := key.GetIntegerValue("UBR"); revisionErr == nil {
		build = fmt.Sprintf("%s.%d", build, revision)
	}
	product, _, err := key.GetStringValue("ProductName")
	if err != nil {
		product = "unknown"
	}
	if display, _, displayErr := key.GetStringValue("DisplayVersion"); displayErr == nil {
		product = fmt.Sprintf("%s %s", product, display)
	}
	return build, product
}

// writeDocument writes one result file and returns its path.
func writeDocument(dir, name string, doc document) (string, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("result directory: %w", err)
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode result: %w", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return "", fmt.Errorf("write result: %w", err)
	}
	return path, nil
}

// fixedPayload returns the fixed payload of the shared benchmark.
func fixedPayload(size int) []byte {
	payload := make([]byte, size)
	block := sha256.Sum256([]byte("btspike payload"))
	for offset := 0; offset < size; {
		block = sha256.Sum256(block[:])
		offset += copy(payload[offset:], block[:])
	}
	return payload
}

// splitDatagrams cuts payload into datagrams of at most the shared size and
// returns the fragments of all of them with their packet identifiers.
func splitDatagrams(payload []byte, mtu int) ([][]byte, error) {
	const datagram = 1200
	fragments := make([][]byte, 0, len(payload)/max(mtu-corebt.HeaderSize, 1)+1)
	packetID := uint32(0)
	for offset := 0; offset < len(payload); {
		packetID++
		size := min(datagram, len(payload)-offset)
		batch, err := splitFragment(payload[offset:offset+size], packetID, mtu)
		if err != nil {
			return nil, err
		}
		fragments = append(fragments, batch...)
		offset += size
	}
	return fragments, nil
}

// bulkReport encodes a bulk report of the control characteristic.
func bulkReport(opcode byte, length, packets int, elapsed time.Duration, sum [sha256.Size]byte) []byte {
	report := make([]byte, bulkReportBytes)
	report[0] = opcode
	binary.BigEndian.PutUint32(report[1:], uint32(length))
	binary.BigEndian.PutUint32(report[5:], uint32(packets))
	binary.BigEndian.PutUint32(report[9:], uint32(elapsed.Milliseconds()))
	copy(report[13:], sum[:])
	return report
}

// mtuReport encodes the ATT payload report of the central.
func mtuReport(payload int) []byte {
	return []byte{controlMTUReport, byte(payload >> 8), byte(payload)}
}

// helloAck encodes the answer to the handshake probe.
func helloAck(payload int) []byte {
	return []byte{
		controlHelloAck, 1,
		byte(payload >> 8), byte(payload),
		0x05, 0xAC, // 1452 bytes of the largest datagram
		0x08, // eight incomplete datagrams
	}
}

// parseHelloAck reads the ATT payload of a handshake answer.
func parseHelloAck(value []byte) (int, bool) {
	if len(value) < helloAckBytes || value[0] != controlHelloAck {
		return 0, false
	}
	return int(value[2])<<8 | int(value[3]), true
}

// parseMTUReport reads the ATT payload report of the central.
func parseMTUReport(value []byte) (int, bool) {
	if len(value) < mtuReportBytes || value[0] != controlMTUReport {
		return 0, false
	}
	return int(value[1])<<8 | int(value[2]), true
}

// parseBulkReport reads a bulk report of the control characteristic. The
// caller checks the opcode, because the central and the peripheral use
// different ones.
func parseBulkReport(value []byte) (int, [sha256.Size]byte, bool) {
	var sum [sha256.Size]byte
	if len(value) < bulkReportBytes {
		return 0, sum, false
	}
	copy(sum[:], value[13:45])
	return int(binary.BigEndian.Uint32(value[1:])), sum, true
}

// milliseconds converts a duration to milliseconds.
func milliseconds(value time.Duration) float64 {
	return float64(value) / float64(time.Millisecond)
}

// throughputKiBS returns the payload throughput in KiB per second.
func throughputKiBS(bytes int, elapsed time.Duration) float64 {
	if elapsed <= 0 {
		return 0
	}
	return float64(bytes) / 1024 / elapsed.Seconds()
}

// nearestRank returns the value at the given percentile of sorted samples.
func nearestRank(sorted []time.Duration, percentile int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := (percentile*len(sorted) + 99) / 100
	return sorted[max(rank-1, 0)]
}

// splitFragment cuts one datagram into fragments of the shared format.
func splitFragment(datagram []byte, packetID uint32, mtu int) ([][]byte, error) {
	return corebt.Split(datagram, corebt.ChannelMain, packetID, mtu)
}

// payloadFromMTU returns the fragment size of an ATT MTU.
func payloadFromMTU(mtu int) int {
	return min(max(mtu-3, 20), 512)
}

// mustGUID parses an interface identifier and ends the process on a malformed
// literal, which is a programming error of this file.
func mustGUID(text string) winrt.GUID {
	parsed, err := winrt.ParseGUID(text)
	if err != nil {
		panic(err)
	}
	return parsed
}
