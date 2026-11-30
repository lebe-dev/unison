//go:build btspike

package btspike

import (
	"encoding/json"
	"fmt"
	"os"
)

// SchemaVersion is the version of the result document.
const SchemaVersion = 1

// Report is the machine-readable result of a spike run.
type Report struct {
	// Schema is the version of this document.
	Schema int `json:"schema"`
	// Harness holds the frozen parameters of the run.
	Harness HarnessInfo `json:"harness"`
	// Environment describes the host that produced the numbers.
	Environment Environment `json:"environment"`
	// Scenarios holds one row per ATT payload size.
	Scenarios []ScenarioResult `json:"scenarios"`
	// TwoPeers holds the concurrent two-peer scenario.
	TwoPeers TwoPeerResult `json:"two_peers"`
}

// HarnessInfo holds the frozen parameters of the run.
type HarnessInfo struct {
	// Simulated reports that the timings come from the link model, not from
	// hardware.
	Simulated bool `json:"simulated"`
	// ATTMtuBytes is the fragment matrix.
	ATTMtuBytes []int `json:"att_mtu_bytes"`
	// ConnectRuns is the number of handshakes per matrix entry.
	ConnectRuns int `json:"connect_runs"`
	// PayloadBytes is the size of the measured transfer.
	PayloadBytes int `json:"payload_bytes"`
	// TwoPeerPayloadBytes is the payload of each concurrent peer.
	TwoPeerPayloadBytes int `json:"two_peer_payload_bytes"`
	// Model holds the timing parameters of the simulated links.
	Model ModelInfo `json:"model"`
	// Limits holds the protocol limits in force.
	Limits LimitsInfo `json:"limits"`
}

// ModelInfo holds the timing parameters of the simulated links.
type ModelInfo struct {
	// ConnectSetupMS is the time before the first fragment.
	ConnectSetupMS float64 `json:"connect_setup_ms"`
	// ConnectionIntervalMS is the connection interval of a link.
	ConnectionIntervalMS float64 `json:"connection_interval_ms"`
	// FragmentsPerEvent is the number of fragments one connection event
	// carries in both directions.
	FragmentsPerEvent int `json:"fragments_per_event"`
	// SlotMS is the time one fragment occupies.
	SlotMS float64 `json:"slot_ms"`
	// QueueBytes bounds the fragments waiting at one end of a link.
	QueueBytes int `json:"queue_bytes"`
	// QueueWaitMS bounds how long a write waits for room.
	QueueWaitMS float64 `json:"queue_wait_ms"`
}

// LimitsInfo holds the protocol limits in force.
type LimitsInfo struct {
	// MaxDatagramBytes is the largest datagram a link carries.
	MaxDatagramBytes int `json:"max_datagram_bytes"`
	// MaxFragmentBatchBytes is the largest fragment batch of one datagram.
	MaxFragmentBatchBytes int `json:"max_fragment_batch_bytes"`
	// FragmentHeaderBytes is the header of one fragment.
	FragmentHeaderBytes int `json:"fragment_header_bytes"`
	// MaxInFlightDatagrams is the number of incomplete datagrams per link.
	MaxInFlightDatagrams int `json:"max_in_flight_datagrams"`
	// ReassemblyBytes is the payload memory of the incomplete datagrams.
	ReassemblyBytes int `json:"reassembly_bytes"`
	// ReassemblyTimeoutMS drops a datagram that stays incomplete.
	ReassemblyTimeoutMS float64 `json:"reassembly_timeout_ms"`
}

// Environment describes the host that produced the numbers.
type Environment struct {
	// GoVersion is the version of the Go toolchain.
	GoVersion string `json:"go_version"`
	// GOOS is the operating system of the host.
	GOOS string `json:"goos"`
	// GOARCH is the architecture of the host.
	GOARCH string `json:"goarch"`
	// QUICGo is the version of quic-go.
	QUICGo string `json:"quic_go"`
}

// ScenarioResult is one row of the fragment matrix.
type ScenarioResult struct {
	// Name identifies the scenario.
	Name string `json:"name"`
	// ATTMtu is the ATT payload size in bytes.
	ATTMtu int `json:"att_mtu"`
	// Connect holds the handshake latency.
	Connect ConnectResult `json:"connect"`
	// Transfer holds the measured transfer.
	Transfer TransferResult `json:"transfer"`
	// PeakQueuedBytes is the largest fragment batch the connection held for one
	// datagram before the link accepted it.
	PeakQueuedBytes int `json:"peak_queued_bytes"`
	// PeakReassemblyBytes is the largest payload memory of incomplete
	// datagrams.
	PeakReassemblyBytes int `json:"peak_reassembly_bytes"`
	// DisconnectMS is the simulated time from the close to the close of the
	// peer.
	DisconnectMS float64 `json:"disconnect_ms"`
	// PayloadSHA256 is the hash of the transferred payload.
	PayloadSHA256 string `json:"payload_sha256"`
	// Corrupted reports a payload that did not arrive intact.
	Corrupted bool `json:"corrupted"`
}

// ConnectResult holds the handshake latency of one matrix entry.
type ConnectResult struct {
	// Samples is the number of handshakes.
	Samples int `json:"samples"`
	// P50MS is the median handshake latency.
	P50MS float64 `json:"p50_ms"`
	// P95MS is the 95th percentile handshake latency.
	P95MS float64 `json:"p95_ms"`
	// MaxMS is the largest handshake latency.
	MaxMS float64 `json:"max_ms"`
}

// TransferResult holds one measured transfer.
type TransferResult struct {
	// PayloadBytes is the number of bytes that arrived.
	PayloadBytes int `json:"payload_bytes"`
	// Fragments is the number of fragments the transfer used.
	Fragments uint64 `json:"fragments"`
	// SimulatedMS is the simulated time of the transfer.
	SimulatedMS float64 `json:"simulated_ms"`
	// ThroughputKiBS is the payload throughput in KiB per second.
	ThroughputKiBS float64 `json:"throughput_kib_s"`
}

// TwoPeerResult holds the concurrent two-peer scenario.
type TwoPeerResult struct {
	// ATTMtu is the ATT payload size in bytes.
	ATTMtu int `json:"att_mtu"`
	// PayloadBytes is the payload of each peer.
	PayloadBytes int `json:"payload_bytes_each"`
	// Peers holds one row per peer.
	Peers []PeerResult `json:"peers"`
	// Corrupted reports a payload that did not arrive intact.
	Corrupted bool `json:"corrupted"`
	// NotMeasured explains why the scenario did not run.
	NotMeasured string `json:"not_measured,omitempty"`
}

// PeerResult is one peer of the two-peer scenario.
type PeerResult struct {
	// ConnectMS is the simulated time of the handshake.
	ConnectMS float64 `json:"connect_ms"`
	// SimulatedMS is the simulated time of the transfer.
	SimulatedMS float64 `json:"simulated_ms"`
	// ThroughputKiBS is the payload throughput in KiB per second.
	ThroughputKiBS float64 `json:"throughput_kib_s"`
	// Fragments is the number of fragments the transfer used.
	Fragments uint64 `json:"fragments"`
}

// WriteFile writes the report as indented JSON.
func (r Report) WriteFile(path string) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("btspike: encode report: %w", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil { //nolint:gosec // The path is chosen by the caller of the harness.
		return fmt.Errorf("btspike: write report: %w", err)
	}
	return nil
}
