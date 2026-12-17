//go:build darwin && cgo && btspike

package btspike

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	darwinbt "github.com/lebe-dev/unison/platform/darwin/bluetooth"
)

// Opcodes of the control characteristic of the shared contract.
const (
	controlStartBulk  = 0x02
	controlBulkDoneUp = 0x03
	controlBulkDone   = 0x82
)

// CentralReport is the measured central path against an external peripheral.
type CentralReport struct {
	Schema      int          `json:"schema"`
	Peer        string       `json:"peer"`
	Environment Environment  `json:"environment"`
	MTU         int          `json:"att_payload_bytes"`
	Connect     ConnectStats `json:"connect"`
	Uplink      Direction    `json:"central_to_peripheral"`
	Downlink    Direction    `json:"peripheral_to_central"`
	Reconnect   *Reconnect   `json:"reconnect"`
	CPU         *CPUUsage    `json:"cpu"`
	Notes       []string     `json:"notes"`
}

// ConnectStats holds the successive connect cycles of one run.
type ConnectStats struct {
	Attempts int     `json:"attempts"`
	Samples  int     `json:"samples"`
	P50MS    float64 `json:"p50_ms"`
	P95MS    float64 `json:"p95_ms"`
	MaxMS    float64 `json:"max_ms"`
}

// Direction is one measured transfer of the central path.
type Direction struct {
	PayloadBytes       int     `json:"payload_bytes"`
	Datagrams          int     `json:"datagrams"`
	Fragments          int     `json:"fragments"`
	ElapsedMS          float64 `json:"elapsed_ms"`
	ThroughputKiBS     float64 `json:"throughput_kib_s"`
	SHA256             string  `json:"sha256"`
	ExpectedSHA256     string  `json:"expected_sha256"`
	Intact             bool    `json:"intact"`
	PeerReportedSHA256 string  `json:"peer_reported_sha256,omitempty"`
	PeakReassembly     int     `json:"peak_reassembly_bytes"`
}

// Reconnect is the reconnect latency after a link loss.
type Reconnect struct {
	Milliseconds float64 `json:"reconnect_ms,omitempty"`
	Measured     bool    `json:"measured"`
	Note         string  `json:"note,omitempty"`
}

// CPUUsage is the sampled processor load of the process.
type CPUUsage struct {
	Samples int     `json:"samples"`
	MeanPct float64 `json:"mean_percent"`
	MaxPct  float64 `json:"max_percent"`
	Wakeups *int    `json:"wakeups"`
}

// ErrNoPeer reports that no peripheral answered within the peer wait.
var ErrNoPeer = errors.New("btspike: no peer")

// CentralOptions configures one central run.
type CentralOptions struct {
	// PeerWait bounds how long the run waits for the peripheral to advertise.
	PeerWait time.Duration
	// Cycles is the number of measured connect and disconnect cycles.
	Cycles int
	// PayloadBytes is the size of each of the two transfers.
	PayloadBytes int
}

// DefaultCentralOptions returns the parameters of the central run.
func DefaultCentralOptions() CentralOptions {
	return CentralOptions{PeerWait: 15 * time.Minute, Cycles: 5, PayloadBytes: 1 << 20}
}

// RunCentral measures the central path against a peripheral of the shared
// service and reports every phase as it happens.
func RunCentral(ctx context.Context, opts CentralOptions, logf func(string, ...any)) (CentralReport, error) {
	report := CentralReport{
		Schema:      1,
		Peer:        "android peripheral of the shared contract",
		Environment: environment(),
		Notes: []string{
			"connect latency runs from the start of a fresh scan to the handshake answer",
			"the peripheral reports its own ATT payload in the handshake answer; the link carries the smaller of both",
			"the adapter of this host cannot be cycled without disrupting the shared radio, so adapter recovery is not measured",
			"wakeups need root, so they are not measured",
		},
	}

	// Wait for the peer to advertise.
	first, err := waitForPeer(ctx, opts.PeerWait, logf)
	if err != nil {
		return report, fmt.Errorf("%w: %w", ErrNoPeer, err)
	}
	report.MTU = first.MTU()
	if first.PeerPayload() == 0 {
		report.Notes = append(report.Notes, "the peripheral did not answer the handshake; the ATT payload is the write length the central negotiated")
	}
	logf("peer found: att payload %d, central write length %d, peer payload %d, setup %s",
		first.MTU(), first.MaxWrite(), first.PeerPayload(), first.Setup())
	_ = first.Close()

	// Connect cycles.
	if opts.Cycles > 0 {
		results := make([]time.Duration, 0, opts.Cycles)
		for cycle := range opts.Cycles {
			link, err := waitForPeer(ctx, time.Minute, logf)
			if err != nil {
				return report, fmt.Errorf("connect cycle %d: %w", cycle+1, err)
			}
			elapsed := link.Setup()
			report.Connect.Attempts++
			results = append(results, elapsed)
			report.Connect.Samples = len(results)
			_ = link.Close()
			logf("connect cycle %d: %s", cycle+1, elapsed.Round(time.Millisecond))
			time.Sleep(time.Second)
		}
		slices.Sort(results)
		report.Connect.P50MS = milliseconds(nearestRank(results, 50))
		report.Connect.P95MS = milliseconds(nearestRank(results, 95))
		report.Connect.MaxMS = milliseconds(results[len(results)-1])
	}

	// Both transfers of one link.
	link, err := waitForPeer(ctx, time.Minute, logf)
	if err != nil {
		return report, fmt.Errorf("transfer link: %w", err)
	}
	defer func() { _ = link.Close() }()
	report.MTU = link.MTU()

	var samples cpuSamples
	samples.start()
	report.Uplink = measureUplink(ctx, link, opts.PayloadBytes, logf)
	time.Sleep(500 * time.Millisecond)
	report.Downlink = measureDownlink(ctx, link, opts.PayloadBytes, logf)
	samples.stop()
	cpu := samples.result()
	report.CPU = &cpu

	report.Reconnect = &Reconnect{Measured: false, Note: "the adapter of this host cannot be cycled while the shared radio carries the Android run"}
	return report, nil
}

// waitForPeer retries the central open until a peripheral answers.
func waitForPeer(ctx context.Context, maxWait time.Duration, logf func(string, ...any)) (*darwinbt.Link, error) {
	deadline := time.Now().Add(maxWait)
	attempt := 0
	for {
		attempt++
		link, err := darwinbt.OpenCentral(ctx)
		if err == nil {
			return link, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		logf("attempt %d: %v", attempt, err)
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("no peripheral within %s", maxWait)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// measureUplink sends the fixed payload over the uplink characteristic.
func measureUplink(ctx context.Context, link *darwinbt.Link, size int, logf func(string, ...any)) Direction {
	result := Direction{PayloadBytes: size}
	payload := centralPayload(size)
	expected := sha256.Sum256(payload)
	result.ExpectedSHA256 = fmt.Sprintf("%x", expected)
	bearer := link.Central()

	started := time.Now()
	packetID := uint32(0)
	fragments := 0
	for offset := 0; offset < len(payload); {
		packetID++
		// The shared contract sends 1200-byte datagrams.
		n := min(1200, len(payload)-offset)
		batch, err := corebt.Split(payload[offset:offset+n], corebt.ChannelMain, packetID, link.MTU())
		if err != nil {
			logf("uplink: split: %v", err)
			return result
		}
		for _, fragment := range batch {
			writeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err := bearer.WriteFragment(writeCtx, fragment)
			cancel()
			if err != nil {
				logf("uplink: write: %v", err)
				return result
			}
			fragments++
		}
		offset += n
		result.Datagrams++
	}
	elapsed := time.Since(started)
	result.ElapsedMS = milliseconds(elapsed)
	result.Fragments = fragments
	result.ThroughputKiBS = throughputKiBS(size, elapsed)
	// The peer verifies the uplink, so this process can only report what it
	// sent.
	result.SHA256 = result.ExpectedSHA256

	reportCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := link.WriteControl(reportCtx, bulkReport(controlBulkDoneUp, size, result.Datagrams, elapsed, expected)); err != nil {
		logf("uplink: report: %v", err)
	}
	logf("uplink: %d bytes, %d datagrams, %d fragments, %.3f ms, %.3f KiB/s, sha256 %s",
		size, result.Datagrams, fragments, result.ElapsedMS, result.ThroughputKiBS, result.SHA256)
	return result
}

// measureDownlink asks the peripheral for the fixed payload and hashes what
// arrives.
func measureDownlink(ctx context.Context, link *darwinbt.Link, size int, logf func(string, ...any)) Direction {
	result := Direction{PayloadBytes: size}
	expected := sha256.Sum256(centralPayload(size))
	result.ExpectedSHA256 = fmt.Sprintf("%x", expected)
	bearer := link.Central()

	reassembler, err := corebt.NewReassembler(corebt.ReassemblyConfig{MTU: link.MTU()})
	if err != nil {
		logf("downlink: reassembler: %v", err)
		return result
	}

	var bulk atomic.Value
	controlCtx, cancelControl := context.WithCancel(ctx)
	defer cancelControl()
	controlDone := make(chan struct{})
	go func() {
		defer close(controlDone)
		for {
			value, err := link.ReadControl(controlCtx, 250*time.Millisecond)
			if err != nil {
				if controlCtx.Err() != nil || errors.Is(err, corebt.ErrClosed) {
					return
				}
				continue
			}
			if len(value) == 45 && value[0] == controlBulkDone {
				bulk.Store(value)
				return
			}
		}
	}()

	request := make([]byte, 5)
	request[0] = controlStartBulk
	binary.BigEndian.PutUint32(request[1:], uint32(size))
	startCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = link.WriteControl(startCtx, request)
	cancel()
	if err != nil {
		logf("downlink: start: %v", err)
		return result
	}

	started := time.Now()
	hasher := sha256.New()
	var received int
	var fragments int
	deadline := time.Now().Add(5 * time.Minute)
	for received < size && time.Now().Before(deadline) {
		readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		raw, err := bearer.ReadFragment(readCtx)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			continue
		}
		fragments++
		fragment, err := corebt.Parse(raw, link.MTU())
		if err != nil {
			logf("downlink: parse: %v", err)
			result.PeakReassembly = reassembler.Stats().PeakBytes
			return result
		}
		datagram, complete, err := reassembler.Push(fragment)
		if err != nil {
			logf("downlink: reassembly: %v", err)
			result.PeakReassembly = reassembler.Stats().PeakBytes
			return result
		}
		if !complete {
			continue
		}
		hasher.Write(datagram)
		received += len(datagram)
		result.Datagrams++
	}
	elapsed := time.Since(started)
	result.ElapsedMS = milliseconds(elapsed)
	result.Fragments = fragments
	result.PeakReassembly = reassembler.Stats().PeakBytes
	result.ThroughputKiBS = throughputKiBS(received, elapsed)
	result.PayloadBytes = received
	result.SHA256 = fmt.Sprintf("%x", hasher.Sum(nil))

	select {
	case <-controlDone:
	case <-time.After(3 * time.Second):
		cancelControl()
	}
	if value, ok := bulk.Load().([]byte); ok {
		result.PeerReportedSHA256 = fmt.Sprintf("%x", value[13:45])
	}
	result.Intact = received == size && result.SHA256 == result.ExpectedSHA256
	logf("downlink: %d bytes, %d datagrams, %d fragments, %.3f ms, %.3f KiB/s, sha256 %s, intact %v",
		received, result.Datagrams, fragments, result.ElapsedMS, result.ThroughputKiBS, result.SHA256, result.Intact)
	return result
}

// bulkReport encodes a bulk report of the control characteristic.
func bulkReport(opcode byte, length, packets int, elapsed time.Duration, sum [sha256.Size]byte) []byte {
	report := make([]byte, 1+4+4+4+sha256.Size)
	report[0] = opcode
	binary.BigEndian.PutUint32(report[1:], uint32(length))
	binary.BigEndian.PutUint32(report[5:], uint32(packets))
	binary.BigEndian.PutUint32(report[9:], uint32(elapsed.Milliseconds()))
	copy(report[13:], sum[:])
	return report
}

// centralPayload returns the fixed payload of the shared benchmark.
func centralPayload(size int) []byte {
	payload := make([]byte, size)
	block := sha256.Sum256([]byte("btspike payload"))
	for offset := 0; offset < size; {
		block = sha256.Sum256(block[:])
		offset += copy(payload[offset:], block[:])
	}
	return payload
}

// cpuSamples samples the processor load of the process.
type cpuSamples struct {
	stopOnce sync.Once
	done     chan struct{}
	mu       sync.Mutex
	values   []float64
}

// start begins the sampling goroutine.
func (c *cpuSamples) start() {
	c.done = make(chan struct{})
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-c.done:
				return
			case <-ticker.C:
				if value, ok := processCPU(); ok {
					c.mu.Lock()
					c.values = append(c.values, value)
					c.mu.Unlock()
				}
			}
		}
	}()
}

// stop ends the sampling goroutine.
func (c *cpuSamples) stop() {
	c.stopOnce.Do(func() { close(c.done) })
}

// result returns the samples.
func (c *cpuSamples) result() CPUUsage {
	c.mu.Lock()
	defer c.mu.Unlock()
	usage := CPUUsage{Samples: len(c.values), Wakeups: nil}
	if len(c.values) == 0 {
		return usage
	}
	var sum float64
	for _, value := range c.values {
		sum += value
		if value > usage.MaxPct {
			usage.MaxPct = value
		}
	}
	usage.MeanPct = sum / float64(len(c.values))
	return usage
}

// processCPU returns the processor load of this process.
func processCPU() (float64, bool) {
	output, err := exec.Command("ps", "-o", "%cpu=", "-p", strconv.Itoa(os.Getpid())).Output() //nolint:gosec // Queries the current process ID.
	if err != nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(string(output)), 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

// WriteFile writes the report as indented JSON.
func (r CentralReport) WriteFile(path string) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600) //nolint:gosec // The path is chosen by the caller of the harness.
}
