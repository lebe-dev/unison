package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// Backend is the Bluetooth backend over BlueZ. It owns one radio of the
// process and implements the port, the capability and the state notifier of the
// shared lifecycle.
type Backend struct {
	*platformbluetooth.Backend
	radio     *Radio
	platform  *linuxPlatform
	closeOnce sync.Once
}

// Interfaces provided by the backend.
var (
	_ ports.Bluetooth              = (*Backend)(nil)
	_ ports.BluetoothCapability    = (*Backend)(nil)
	_ ports.BluetoothStateNotifier = (*Backend)(nil)
)

// NewBackend returns the BlueZ backend of the process. The radio connects to
// the system bus on first use.
func NewBackend(cfg Config) *Backend {
	return newBackend(New(cfg))
}

// NewBackendWithBus returns a BlueZ backend over the given bus. A nil bus
// reports an unsupported radio.
func NewBackendWithBus(bus Bus, cfg Config) *Backend {
	return newBackend(NewWithBus(bus, cfg))
}

// newBackend wraps one radio in the shared backend.
func newBackend(radio *Radio) *Backend {
	platform := &linuxPlatform{radio: radio, log: slog.New(slog.DiscardHandler)}
	return &Backend{
		Backend:  platformbluetooth.New(platform),
		radio:    radio,
		platform: platform,
	}
}

// SetLogger sets the logger of the backend, the radio and every session.
func (b *Backend) SetLogger(log *slog.Logger) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	b.Backend.SetLogger(log)
	b.platform.setLogger(log)
}

// StateChanged returns the channel of the radio state changes.
func (b *Backend) StateChanged() <-chan struct{} { return b.radio.StateChanged() }

// Close stops the session and releases the bus and its subscriptions. A closed
// backend cannot start again.
func (b *Backend) Close() error {
	b.closeOnce.Do(func() {
		_ = b.Stop()
		_ = b.radio.Close()
	})
	return nil
}

// linuxPlatform is the BlueZ radio of the process.
type linuxPlatform struct {
	radio *Radio

	mu  sync.Mutex
	log *slog.Logger
}

// State returns the state of the radio.
func (p *linuxPlatform) State() ports.BluetoothState { return p.radio.State() }

// Capability reports whether the system provides a usable adapter. It only
// reads the bus and creates no session.
func (p *linuxPlatform) Capability() ports.BluetoothState { return p.radio.Capability() }

// setLogger stores the logger of the sessions.
func (p *linuxPlatform) setLogger(log *slog.Logger) {
	p.mu.Lock()
	p.log = log
	p.mu.Unlock()
}

// logger returns the logger of the sessions.
func (p *linuxPlatform) logger() *slog.Logger {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return p.log
}

// Open starts a radio session: the adapter subscription, the GATT peripheral
// and the central.
func (p *linuxPlatform) Open(ctx context.Context, cfg platformbluetooth.Config) (platformbluetooth.Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := p.radio.Start(ctx); err != nil {
		if errors.Is(err, errClosed) {
			return nil, corebt.ErrClosed
		}
		return nil, err
	}
	adapter, ok := p.radio.Adapter()
	bus := p.radio.Bus()
	if bus == nil || !ok {
		return nil, radioFailure(p.radio.State())
	}
	if !adapter.Powered() {
		return nil, ports.ErrBluetoothOff
	}
	peripheralBus, ok := bus.(PeripheralBus)
	if !ok {
		return nil, ports.ErrBluetoothUnsupported
	}
	if len(cfg.Metadata) > corebt.MaxMetadataSize {
		return nil, fmt.Errorf("%w: metadata of %d bytes", platformbluetooth.ErrConfig, len(cfg.Metadata))
	}

	log := p.logger()
	central := NewCentral(p.radio)
	central.SetLogger(log)

	sessionCtx, cancel := context.WithCancel(ctx)
	peripheral := NewPeripheral(peripheralBus, PeripheralConfig{
		Adapter:   adapter.Path(),
		Metadata:  cfg.Metadata,
		Advertise: cfg.Advertise,
	})
	if err := peripheral.Start(sessionCtx); err != nil {
		cancel()
		_ = central.Close()
		return nil, peripheralStartFailure(err)
	}

	return &linuxSession{
		bus:        bus,
		central:    central,
		peripheral: peripheral,
		log:        log,
		ctx:        sessionCtx,
		cancel:     cancel,
		done:       make(chan struct{}),
	}, nil
}

// peripheralStartFailure maps a failed GATT registration. A backend that cannot
// register the application is a retryable session failure, not a daemon
// failure.
func peripheralStartFailure(err error) error {
	switch {
	case errors.Is(err, ErrPeripheralMetadata):
		return fmt.Errorf("%w: %w", platformbluetooth.ErrConfig, err)
	case errors.Is(err, ErrPeripheralBus), errors.Is(err, ErrPeripheralAdapter):
		return ports.ErrBluetoothUnsupported
	case errors.Is(err, errClosed):
		return corebt.ErrClosed
	default:
		return fmt.Errorf("%w: %w", ports.ErrBluetoothBusy, err)
	}
}

// linuxSession is one radio session. It owns the peripheral, the central and
// the discovery burst of the session.
type linuxSession struct {
	bus        Bus
	central    *Central
	peripheral *Peripheral
	log        *slog.Logger

	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once

	mu         sync.Mutex
	scanCancel context.CancelFunc
	scanEvents <-chan ports.BluetoothCandidate
	closed     bool
}

// linuxSession implements the platform session.
var _ platformbluetooth.Session = (*linuxSession)(nil)

// SetMetadata replaces the metadata record of the peripheral.
func (s *linuxSession) SetMetadata(metadata []byte) error {
	if s.isClosed() {
		return corebt.ErrClosed
	}
	if err := s.peripheral.SetMetadata(metadata); err != nil {
		switch {
		case errors.Is(err, ErrPeripheralNotStarted):
			return corebt.ErrClosed
		case errors.Is(err, ErrPeripheralMetadata):
			return fmt.Errorf("%w: %w", platformbluetooth.ErrConfig, err)
		default:
			return err
		}
	}
	return nil
}

// StartScan starts one discovery session shared by every burst.
func (s *linuxSession) StartScan() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return corebt.ErrClosed
	}
	if s.scanEvents != nil {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(s.ctx)
	events, err := s.central.Scan(ctx)
	if err != nil {
		cancel()
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.scanEvents != nil {
		cancel()
		return nil
	}
	s.scanCancel = cancel
	s.scanEvents = events
	return nil
}

// StopScan stops the discovery session.
func (s *linuxSession) StopScan() error {
	s.endScan(nil)
	return nil
}

// endScan clears the discovery session. A closed channel clears only its own
// session, so a burst that starts meanwhile keeps its state.
func (s *linuxSession) endScan(events <-chan ports.BluetoothCandidate) {
	s.mu.Lock()
	if events != nil && s.scanEvents != events {
		s.mu.Unlock()
		return
	}
	cancel := s.scanCancel
	s.scanCancel = nil
	s.scanEvents = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// NextCandidate returns one candidate of the running discovery session.
func (s *linuxSession) NextCandidate(wait time.Duration) (platformbluetooth.Candidate, error) {
	s.mu.Lock()
	events := s.scanEvents
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return platformbluetooth.Candidate{}, corebt.ErrClosed
	}
	if events == nil {
		return platformbluetooth.Candidate{}, platformbluetooth.ErrTimeout
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case candidate, ok := <-events:
		if !ok {
			s.endScan(events)
			return platformbluetooth.Candidate{}, corebt.ErrClosed
		}
		return platformbluetooth.Candidate{ID: candidate.ID, Metadata: candidate.Metadata}, nil
	case <-timer.C:
		return platformbluetooth.Candidate{}, platformbluetooth.ErrTimeout
	case <-s.done:
		return platformbluetooth.Candidate{}, corebt.ErrClosed
	}
}

// Connect opens one link to the candidate and starts its data plane.
func (s *linuxSession) Connect(ctx context.Context, id string) (platformbluetooth.Link, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.isClosed() {
		return nil, corebt.ErrClosed
	}
	peer, err := s.central.Connect(ctx, id)
	if err != nil {
		return nil, err
	}
	bearer, err := openCentralLink(ctx, s.bus, peer, s.log)
	if err != nil {
		releaseCtx, cancel := context.WithTimeout(context.Background(), callTimeout)
		_ = peer.Disconnect(releaseCtx)
		cancel()
		return nil, err
	}
	return bearer, nil
}

// Accept returns the next link a central opened.
func (s *linuxSession) Accept(wait time.Duration) (platformbluetooth.Link, error) {
	if s.isClosed() {
		return nil, corebt.ErrClosed
	}
	link, err := s.peripheral.Accept(wait)
	if err != nil {
		switch {
		case errors.Is(err, ErrPeripheralTimeout):
			return nil, platformbluetooth.ErrTimeout
		case errors.Is(err, ErrPeripheralClosed):
			return nil, corebt.ErrClosed
		default:
			return nil, corebt.ErrLinkLost
		}
	}
	return newPeripheralBearer(link, s.log), nil
}

// Close stops the discovery, the central, the peripheral and the session
// context. The links of the session close with it.
func (s *linuxSession) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		cancel := s.scanCancel
		s.scanCancel = nil
		s.scanEvents = nil
		s.mu.Unlock()

		if cancel != nil {
			cancel()
		}
		s.cancel()
		close(s.done)
		_ = s.central.Close()
		_ = s.peripheral.Close()
	})
	return nil
}

// isClosed reports whether the session ended.
func (s *linuxSession) isClosed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}
