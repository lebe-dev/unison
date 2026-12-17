//go:build btspike

package btspike

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/lebe-dev/unison/core/bluetooth"
)

// Harness holds the frozen parameters of a spike run.
type Harness struct {
	// Model holds the timing parameters of the simulated links.
	Model Model
	// Matrix is the matrix of ATT payload sizes.
	Matrix []int
	// ConnectRuns is the number of handshakes per matrix entry.
	ConnectRuns int
	// PayloadBytes is the size of the measured transfer of one link.
	PayloadBytes int
	// TwoPeerBytes is the payload of each of the two concurrent peers.
	TwoPeerBytes int
}

// DefaultHarness returns the frozen parameters of the spike.
func DefaultHarness() Harness {
	return Harness{
		Model:        DefaultModel(),
		Matrix:       []int{20, 64, 182, 244, 512},
		ConnectRuns:  5,
		PayloadBytes: 1 << 20,
		TwoPeerBytes: 256 << 10,
	}
}

// withDefaults fills the zero fields with the package defaults.
func (h Harness) withDefaults() Harness {
	defaults := DefaultHarness()
	if h.ConnectRuns <= 0 {
		h.ConnectRuns = defaults.ConnectRuns
	}
	if h.PayloadBytes <= 0 {
		h.PayloadBytes = defaults.PayloadBytes
	}
	if h.TwoPeerBytes <= 0 {
		h.TwoPeerBytes = defaults.TwoPeerBytes
	}
	if len(h.Matrix) == 0 {
		h.Matrix = defaults.Matrix
	}
	h.Model = h.Model.WithDefaults()
	return h
}

// ErrLinkUnavailable reports a scenario that a factory cannot open, for
// example a concurrent second link on a machine with one radio. The harness
// records such a scenario as not measured instead of failing.
var ErrLinkUnavailable = errors.New("btspike: the link is unavailable")

// Pair is one opened link that the harness measures.
type Pair struct {
	// Client is the end that dials.
	Client *bluetooth.Conn
	// Server is the end that accepts.
	Server *bluetooth.Conn
	// Clock is the simulated time of the link.
	Clock *Clock
	// Setup is the measured time from the start of the scan to the first
	// fragment of a hardware link. A zero value uses the model setup.
	Setup time.Duration
	// Close releases the link.
	Close func()
}

// PairFactory opens one link with the given ATT payload size.
type PairFactory func(mtu int) (Pair, error)

// Run measures every row of the matrix and the two-peer scenario over
// simulated links.
func (h Harness) Run(t testing.TB) Report {
	t.Helper()
	return h.runLinks(t, h.InMemory(), true)
}

// RunLinks measures every row of the matrix and the two-peer scenario over the
// links of the factory.
func (h Harness) RunLinks(t testing.TB, open PairFactory) Report {
	t.Helper()
	return h.runLinks(t, open, false)
}

// runLinks measures every row of the matrix and the two-peer scenario over the
// links of the factory and records whether timings are simulated.
func (h Harness) runLinks(t testing.TB, open PairFactory, simulated bool) Report {
	t.Helper()
	h = h.withDefaults()
	certs := newCertificates(t)
	report := Report{
		Schema:      SchemaVersion,
		Harness:     h.info(simulated),
		Environment: environment(),
	}
	for _, mtu := range h.Matrix {
		t.Logf("btspike: measuring the %d-byte ATT payload", mtu)
		connect := h.measureConnect(t, open, certs, mtu)
		outcome := h.measureTransfer(t, open, certs, mtu)
		report.Scenarios = append(report.Scenarios, ScenarioResult{
			Name:    fmt.Sprintf("handshake+transfer@%d", mtu),
			ATTMtu:  mtu,
			Connect: connect,
			Transfer: TransferResult{
				PayloadBytes:   outcome.bytes,
				Fragments:      outcome.fragments,
				SimulatedMS:    milliseconds(outcome.transfer),
				ThroughputKiBS: throughputKiBS(outcome.bytes, outcome.transfer),
			},
			PeakQueuedBytes:     outcome.peakQueued,
			PeakReassemblyBytes: outcome.peakReassembly,
			DisconnectMS:        milliseconds(outcome.disconnect),
			PayloadSHA256:       fmt.Sprintf("%x", outcome.payloadSum),
			Corrupted:           outcome.corrupted,
		})
	}
	report.TwoPeers = h.measureTwoPeers(t, open, certs)
	return report
}

// InMemory returns the factory of the simulated links.
func (h Harness) InMemory() PairFactory {
	return func(mtu int) (Pair, error) {
		link, err := NewLink(mtu, h.Model)
		if err != nil {
			return Pair{}, err
		}
		name := fmt.Sprintf("link-%d", mtu)
		now := link.Clock().Time
		client, err := bluetooth.NewConn(link.Bearer(ClientSide),
			bluetooth.Addr{ID: name + "-client"},
			bluetooth.ConnConfig{Peer: bluetooth.Addr{ID: name + "-server"}, Now: now})
		if err != nil {
			_ = link.Close()
			return Pair{}, err
		}
		server, err := bluetooth.NewConn(link.Bearer(ServerSide),
			bluetooth.Addr{ID: name + "-server"},
			bluetooth.ConnConfig{Peer: bluetooth.Addr{ID: name + "-client"}, Now: now})
		if err != nil {
			_ = client.Close()
			_ = link.Close()
			return Pair{}, err
		}
		return Pair{
			Client: client,
			Server: server,
			Clock:  link.Clock(),
			Close: func() {
				_ = client.Close()
				_ = server.Close()
				_ = link.Close()
			},
		}, nil
	}
}

// info returns the harness section of the report.
func (h Harness) info(simulated bool) HarnessInfo {
	model := h.Model.WithDefaults()
	return HarnessInfo{
		Simulated:           simulated,
		ATTMtuBytes:         slices.Clone(h.Matrix),
		ConnectRuns:         h.ConnectRuns,
		PayloadBytes:        h.PayloadBytes,
		TwoPeerPayloadBytes: h.TwoPeerBytes,
		Model: ModelInfo{
			ConnectSetupMS:       milliseconds(model.ConnectSetup),
			ConnectionIntervalMS: milliseconds(model.ConnInterval),
			FragmentsPerEvent:    model.FragmentsPerEvent,
			SlotMS:               milliseconds(model.Slot()),
			QueueBytes:           model.QueueBytes,
			QueueWaitMS:          milliseconds(model.QueueWait),
		},
		Limits: LimitsInfo{
			MaxDatagramBytes:      bluetooth.MaxDatagramSize,
			MaxFragmentBatchBytes: bluetooth.MaxFragmentBatchBytes,
			FragmentHeaderBytes:   bluetooth.HeaderSize,
			MaxInFlightDatagrams:  bluetooth.DefaultMaxDatagrams,
			ReassemblyBytes:       bluetooth.DefaultMaxBytes,
			ReassemblyTimeoutMS:   milliseconds(bluetooth.DefaultReassemblyTimeout),
		},
	}
}

// measureConnect measures the handshakes of one matrix entry.
func (h Harness) measureConnect(t testing.TB, open PairFactory, certs certificates, mtu int) ConnectResult {
	t.Helper()
	samples := make([]time.Duration, 0, h.ConnectRuns)
	for range h.ConnectRuns {
		samples = append(samples, h.measureHandshake(t, open, certs, mtu))
	}
	slices.Sort(samples)
	return ConnectResult{
		Samples: len(samples),
		P50MS:   milliseconds(nearestRank(samples, 50)),
		P95MS:   milliseconds(nearestRank(samples, 95)),
		MaxMS:   milliseconds(samples[len(samples)-1]),
	}
}

// measureHandshake returns the simulated time of one handshake including the
// connect setup of the model.
func (h Harness) measureHandshake(t testing.TB, open PairFactory, certs certificates, mtu int) time.Duration {
	t.Helper()
	link, err := open(mtu)
	if err != nil {
		t.Fatalf("open link: %v", err)
	}
	defer link.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	listener, err := quic.Listen(link.Server, certs.server, quicConfig())
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = listener.Close() }()

	start := link.Clock.Now()
	conn, err := quic.Dial(ctx, link.Client, serverAddress, certs.client, quicConfig())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.CloseWithError(0, "") }()
	return link.Clock.Since(start) + h.setup(link)
}

// setup returns the setup time of a link: the measured setup of a hardware link
// or the model setup of a simulated one.
func (h Harness) setup(link Pair) time.Duration {
	if link.Setup > 0 {
		return link.Setup
	}
	return h.Model.WithDefaults().ConnectSetup
}

// measureTransfer measures the 1 MiB transfer of one matrix entry.
func (h Harness) measureTransfer(t testing.TB, open PairFactory, certs certificates, mtu int) transferOutcome {
	t.Helper()
	link, err := open(mtu)
	if err != nil {
		t.Fatalf("open link: %v", err)
	}
	defer link.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	payload := fixedPayload(t, h.PayloadBytes)
	outcome, err := transfer(ctx, link, certs, payload)
	if err != nil {
		t.Fatalf("transfer: %v", err)
	}
	return outcome
}

// measureTwoPeers measures two concurrent transfers over two links.
func (h Harness) measureTwoPeers(t testing.TB, open PairFactory, certs certificates) TwoPeerResult {
	t.Helper()
	const mtu = 244
	payload := fixedPayload(t, h.TwoPeerBytes)
	result := TwoPeerResult{ATTMtu: mtu, PayloadBytes: h.TwoPeerBytes}
	outcomes := make([]transferOutcome, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for peer := range outcomes {
		wg.Go(func() {
			link, err := open(mtu)
			if err != nil {
				errs[peer] = err
				return
			}
			defer link.Close()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			outcomes[peer], errs[peer] = transfer(ctx, link, certs, payload)
			outcomes[peer].setup = link.Setup
			outcomes[peer].modelSetup = h.Model.WithDefaults().ConnectSetup
		})
	}
	wg.Wait()
	for peer := range outcomes {
		if errors.Is(errs[peer], ErrLinkUnavailable) {
			result.NotMeasured = errs[peer].Error()
			return result
		}
		if errs[peer] != nil {
			t.Fatalf("peer %d: %v", peer, errs[peer])
		}
		outcome := outcomes[peer]
		setup := outcome.modelSetup
		if outcome.setup > 0 {
			setup = outcome.setup
		}
		result.Peers = append(result.Peers, PeerResult{
			ConnectMS:      milliseconds(outcome.connect + setup),
			SimulatedMS:    milliseconds(outcome.transfer),
			ThroughputKiBS: throughputKiBS(outcome.bytes, outcome.transfer),
			Fragments:      outcome.fragments,
		})
		result.Corrupted = result.Corrupted || outcome.corrupted
	}
	return result
}

// transferOutcome holds the result of one measured transfer.
type transferOutcome struct {
	connect        time.Duration
	setup          time.Duration
	modelSetup     time.Duration
	transfer       time.Duration
	disconnect     time.Duration
	fragments      uint64
	bytes          int
	peakQueued     int
	peakReassembly int
	payloadSum     [sha256.Size]byte
	corrupted      bool
}

// acceptResult is the result of accepting a connection.
type acceptResult struct {
	conn *quic.Conn
	err  error
}

// readOutcome is the result of reading the transfer on the server side.
type readOutcome struct {
	bytes int
	sum   [sha256.Size]byte
	err   error
}

// transfer runs one QUIC connection over the link and sends the payload from
// the client to the server.
func transfer(ctx context.Context, link Pair, certs certificates, payload []byte) (transferOutcome, error) {
	var outcome transferOutcome
	listener, err := quic.Listen(link.Server, certs.server, quicConfig())
	if err != nil {
		return outcome, fmt.Errorf("listen: %w", err)
	}
	defer func() { _ = listener.Close() }()

	accepted := make(chan acceptResult, 1)
	go func() {
		conn, err := listener.Accept(ctx)
		accepted <- acceptResult{conn: conn, err: err}
	}()

	start := link.Clock.Now()
	client, err := quic.Dial(ctx, link.Client, serverAddress, certs.client, quicConfig())
	outcome.connect = link.Clock.Since(start)
	if err != nil {
		return outcome, fmt.Errorf("dial: %w", err)
	}
	defer func() { _ = client.CloseWithError(0, "") }()

	acceptedConn := <-accepted
	if acceptedConn.err != nil {
		return outcome, fmt.Errorf("accept: %w", acceptedConn.err)
	}
	server := acceptedConn.conn
	defer func() { _ = server.CloseWithError(0, "") }()

	read := make(chan readOutcome, 1)
	go func() {
		stream, err := server.AcceptStream(ctx)
		if err != nil {
			read <- readOutcome{err: err}
			return
		}
		defer func() { _ = stream.Close() }()
		hasher := sha256.New()
		n, err := io.Copy(hasher, stream)
		if err != nil {
			read <- readOutcome{err: err}
			return
		}
		var sum [sha256.Size]byte
		copy(sum[:], hasher.Sum(nil))
		_, err = stream.Write([]byte{1})
		read <- readOutcome{bytes: int(n), sum: sum, err: err}
	}()

	before := linkFragments(link)
	start = link.Clock.Now()
	stream, err := client.OpenStreamSync(ctx)
	if err != nil {
		return outcome, fmt.Errorf("open stream: %w", err)
	}
	if _, err := stream.Write(payload); err != nil {
		return outcome, fmt.Errorf("write payload: %w", err)
	}
	if err := stream.Close(); err != nil {
		return outcome, fmt.Errorf("close stream: %w", err)
	}
	if _, err := io.ReadFull(stream, make([]byte, 1)); err != nil {
		return outcome, fmt.Errorf("read acknowledgement: %w", err)
	}
	outcome.transfer = link.Clock.Since(start)
	outcome.fragments = linkFragments(link) - before

	readResult := <-read
	if readResult.err != nil {
		return outcome, fmt.Errorf("read payload: %w", readResult.err)
	}
	want := sha256.Sum256(payload)
	outcome.bytes = readResult.bytes
	outcome.payloadSum = want
	outcome.corrupted = readResult.bytes != len(payload) || readResult.sum != want
	outcome.peakQueued = max(link.Client.Stats().PeakQueuedBytes, link.Server.Stats().PeakQueuedBytes)
	outcome.peakReassembly = max(link.Client.Stats().Reassembly.PeakBytes, link.Server.Stats().Reassembly.PeakBytes)
	outcome.disconnect = disconnect(link, client, server)
	return outcome, nil
}

// disconnect closes the client connection and returns the simulated time until
// the server observes the close.
func disconnect(link Pair, client, server *quic.Conn) time.Duration {
	start := link.Clock.Now()
	_ = client.CloseWithError(0, "spike done")
	done := server.Context().Done()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		link.Close()
		<-done
	}
	return link.Clock.Since(start)
}

// linkFragments returns the number of fragments both ends sent.
func linkFragments(link Pair) uint64 {
	return link.Client.Stats().FragmentsSent + link.Server.Stats().FragmentsSent
}
