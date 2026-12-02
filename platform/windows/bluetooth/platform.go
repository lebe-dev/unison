//go:build !btspike

package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// sessionRoles are the two roles of one radio session. The central discovers
// and dials peers, the peripheral advertises and accepts them.
type sessionRoles struct {
	central    *Central
	peripheral *Peripheral
}

// windowsPlatform is the Windows radio behind the shared lifecycle. It owns the
// adapter subscription, the peripheral and the central of one session.
type windowsPlatform struct {
	radio *Radio

	// build creates the roles of a new session. It is replaced by a fake in
	// tests; production builds one peripheral over the runtime of the radio.
	build func(context.Context, platformbluetooth.Config) (sessionRoles, error)

	mu     sync.Mutex
	log    *slog.Logger
	active bool
}

// windowsPlatform implements the shared platform seam.
var _ platformbluetooth.Platform = (*windowsPlatform)(nil)

// newWindowsPlatform returns the platform over the radio.
func newWindowsPlatform(radio *Radio) *windowsPlatform {
	platform := &windowsPlatform{
		radio: radio,
		log:   slog.New(slog.DiscardHandler),
	}
	platform.build = platform.openRoles
	return platform
}

// State returns the radio state snapshot.
func (p *windowsPlatform) State() ports.BluetoothState { return p.radio.State() }

// Capability reports whether the platform provides a radio without opening it.
func (p *windowsPlatform) Capability() ports.BluetoothState { return p.radio.Capability() }

// setLogger stores the logger of the sessions.
func (p *windowsPlatform) setLogger(log *slog.Logger) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	p.mu.Lock()
	p.log = log
	p.mu.Unlock()
}

// logger returns the logger of the sessions.
func (p *windowsPlatform) logger() *slog.Logger {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return p.log
}

// Open starts one radio session: the adapter subscription, the GATT peripheral
// and the discovery central. A second session while one runs reports busy.
func (p *windowsPlatform) Open(ctx context.Context, cfg platformbluetooth.Config) (platformbluetooth.Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(cfg.Metadata) > corebt.MaxMetadataSize {
		return nil, fmt.Errorf("%w: metadata of %d bytes", platformbluetooth.ErrConfig, len(cfg.Metadata))
	}

	if !p.claim() {
		return nil, ports.ErrBluetoothBusy
	}
	opened := false
	defer func() {
		if !opened {
			p.release()
		}
	}()

	if err := p.radio.Start(ctx); err != nil {
		if errors.Is(err, errRadioClosed) {
			return nil, corebt.ErrClosed
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		if mapped := availability(p.radio.State()); mapped != nil {
			return nil, mapped
		}
		return nil, err
	}
	if err := availability(p.radio.State()); err != nil {
		return nil, err
	}
	roles := p.radio.Roles()
	if !roles.LowEnergy || !roles.Central || !roles.Peripheral {
		return nil, ports.ErrBluetoothUnsupported
	}

	p.mu.Lock()
	build := p.build
	log := p.log
	p.mu.Unlock()

	created, err := build(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if created.central == nil || created.peripheral == nil {
		if created.central != nil {
			_ = created.central.Close()
		}
		return nil, ports.ErrBluetoothUnsupported
	}

	sessionCtx, cancel := context.WithCancel(ctx)
	if err := created.peripheral.Start(sessionCtx); err != nil {
		cancel()
		_ = created.central.Close()
		_ = created.peripheral.Close()
		return nil, peripheralStartFailure(err)
	}
	opened = true
	return newWindowsSession(sessionCtx, cancel, created.central, created.peripheral, log, p.release), nil
}

// openRoles builds the peripheral and the central over the runtime of the radio.
func (p *windowsPlatform) openRoles(ctx context.Context, cfg platformbluetooth.Config) (sessionRoles, error) {
	central := NewCentral(p.radio)
	central.SetLogger(p.logger())
	rt, err := radioRuntime(p.radio)
	if err != nil {
		_ = central.Close()
		return sessionRoles{}, err
	}
	peripheral := NewPeripheral(rt, PeripheralConfig{
		Metadata:  cfg.Metadata,
		Advertise: cfg.Advertise,
	})
	return sessionRoles{central: central, peripheral: peripheral}, nil
}

// claim marks the platform busy. It reports whether the session may start.
func (p *windowsPlatform) claim() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active {
		return false
	}
	p.active = true
	return true
}

// release marks the platform idle after a session ends.
func (p *windowsPlatform) release() {
	p.mu.Lock()
	p.active = false
	p.mu.Unlock()
}

// peripheralStartFailure maps a failed GATT registration. A backend that cannot
// register the service is a retryable session failure, not a daemon failure.
func peripheralStartFailure(err error) error {
	switch {
	case errors.Is(err, ErrPeripheralMetadata):
		return fmt.Errorf("%w: %w", platformbluetooth.ErrConfig, err)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, errRadioClosed):
		return corebt.ErrClosed
	default:
		return fmt.Errorf("%w: %w", ports.ErrBluetoothBusy, err)
	}
}
