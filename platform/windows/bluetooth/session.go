//go:build !btspike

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

// windowsSession is one radio session. It owns the peripheral, the central and
// the discovery burst of the session.
type windowsSession struct {
	central    *Central
	peripheral *Peripheral
	log        *slog.Logger

	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
	onClose   func()

	mu         sync.Mutex
	scanCancel context.CancelFunc
	scanEvents <-chan ports.BluetoothCandidate
	closed     bool
}

// windowsSession implements the shared session seam.
var _ platformbluetooth.Session = (*windowsSession)(nil)

// newWindowsSession returns a session over the two roles. onClose runs once when
// the session ends, so the platform can accept a new one.
func newWindowsSession(ctx context.Context, cancel context.CancelFunc, central *Central, peripheral *Peripheral, log *slog.Logger, onClose func()) *windowsSession {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &windowsSession{
		central:    central,
		peripheral: peripheral,
		log:        log,
		ctx:        ctx,
		cancel:     cancel,
		done:       make(chan struct{}),
		onClose:    onClose,
	}
}

// SetMetadata replaces the metadata record of the peripheral.
func (s *windowsSession) SetMetadata(metadata []byte) error {
	if s.isClosed() {
		return corebt.ErrClosed
	}
	if err := s.peripheral.SetMetadata(metadata); err != nil {
		switch {
		case errors.Is(err, ErrPeripheralClosed):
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
func (s *windowsSession) StartScan() error {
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
	if s.closed {
		cancel()
		return corebt.ErrClosed
	}
	if s.scanEvents != nil {
		cancel()
		return nil
	}
	s.scanCancel = cancel
	s.scanEvents = events
	return nil
}

// StopScan stops the discovery session.
func (s *windowsSession) StopScan() error {
	s.endScan(nil)
	return nil
}

// endScan clears one discovery session. A closed channel clears only its own
// session, so a burst that starts meanwhile keeps its state.
func (s *windowsSession) endScan(events <-chan ports.BluetoothCandidate) {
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

// NextCandidate returns one candidate of the running discovery session or
// platformbluetooth.ErrTimeout after the wait.
func (s *windowsSession) NextCandidate(wait time.Duration) (platformbluetooth.Candidate, error) {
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

	if wait <= 0 {
		select {
		case candidate, ok := <-events:
			if !ok {
				s.endScan(events)
				return platformbluetooth.Candidate{}, corebt.ErrClosed
			}
			return sessionCandidate(candidate), nil
		default:
			return platformbluetooth.Candidate{}, platformbluetooth.ErrTimeout
		}
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case candidate, ok := <-events:
		if !ok {
			s.endScan(events)
			return platformbluetooth.Candidate{}, corebt.ErrClosed
		}
		return sessionCandidate(candidate), nil
	case <-timer.C:
		return platformbluetooth.Candidate{}, platformbluetooth.ErrTimeout
	case <-s.done:
		return platformbluetooth.Candidate{}, corebt.ErrClosed
	}
}

// sessionCandidate converts one port candidate to the shared value.
func sessionCandidate(candidate ports.BluetoothCandidate) platformbluetooth.Candidate {
	return platformbluetooth.Candidate{
		ID:       candidate.ID,
		Metadata: append([]byte(nil), candidate.Metadata...),
	}
}

// Connect opens one link to the candidate and starts its data plane.
func (s *windowsSession) Connect(ctx context.Context, id string) (platformbluetooth.Link, error) {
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
	link, err := newCentralLink(peer)
	if err != nil {
		_ = peer.Close()
		return nil, err
	}
	return link, nil
}

// Accept returns the next link a central opened.
func (s *windowsSession) Accept(wait time.Duration) (platformbluetooth.Link, error) {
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
	bearer, err := wrapPeripheralLink(link)
	if err != nil {
		_ = link.Close()
		return nil, err
	}
	return bearer, nil
}

// Close stops the discovery, the central, the peripheral and the session
// context. The links of the session close with it.
func (s *windowsSession) Close() error {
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
		_ = s.central.Close()
		_ = s.peripheral.Close()
		close(s.done)
		if s.onClose != nil {
			s.onClose()
		}
		s.log.Debug("bluetooth session stopped")
	})
	return nil
}

// isClosed reports whether the session ended.
func (s *windowsSession) isClosed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}
