//go:build !btspike

package bluetooth

import (
	"context"
	"fmt"
	"time"
)

// Advertisement timings. The platform may report aborted right after a start
// and started a few seconds later, so a start waits for a live state instead of
// trusting the first status.
var (
	advertisementStartTimeout  = 10 * time.Second
	advertisementPollInterval  = 50 * time.Millisecond
	advertisementRetryDelay    = 300 * time.Millisecond
	advertisementAttempts      = 3
	advertisementWatchInterval = time.Second
	advertisementRestartDelay  = 300 * time.Millisecond
)

// advertisementView is the last advertisement the peripheral published.
type advertisementView struct {
	mode     advertisementMode
	status   advertisementStatus
	fallback bool
}

// startAdvertising publishes the service, waiting for a live status. A
// discoverable advertisement that drops data is retried without the OS
// friendly name, which keeps the service UUID in the main advertisement.
func (p *Peripheral) startAdvertising(ctx context.Context) error {
	p.advertiseMu.Lock()
	defer p.advertiseMu.Unlock()

	var (
		lastErr      error
		incomplete   bool
		incompleteAt advertisementMode
	)
	for _, mode := range []advertisementMode{defaultAdvertisementMode, fallbackAdvertisementMode} {
		for attempt := range advertisementAttempts {
			status, err := p.attemptAdvertisement(ctx, mode)
			if err == nil && status == advertisementStarted {
				p.setAdvertisement(mode, status, mode != defaultAdvertisementMode)
				p.live.Store(true)
				return nil
			}
			if err == nil && status == advertisementStartedWithoutData {
				if !incomplete {
					incomplete = true
					incompleteAt = mode
				}
				break
			}
			lastErr = err
			if attempt+1 < advertisementAttempts {
				if err := waitOrDone(ctx, advertisementRetryDelay); err != nil {
					return err
				}
			}
		}
	}
	if incomplete {
		// The UUID may still be on air, but the OS dropped some data. Keep the
		// advertisement and record the degraded state for the hardware pass.
		p.setAdvertisement(incompleteAt, advertisementStartedWithoutData, incompleteAt != defaultAdvertisementMode)
		p.live.Store(true)
		return nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("%w: no live advertisement", ErrPeripheralProtocol)
	}
	return fmt.Errorf("bluetooth: advertising did not start: %w", lastErr)
}

// attemptAdvertisement stops the old advertisement and publishes one mode.
func (p *Peripheral) attemptAdvertisement(ctx context.Context, mode advertisementMode) (advertisementStatus, error) {
	_ = p.platform.StopAdvertising()
	if err := p.platform.StartAdvertising(ctx, mode); err != nil {
		return advertisementCreated, err
	}
	return p.waitForAdvertisement(ctx)
}

// waitForAdvertisement waits until the platform reports a live advertisement.
// An aborted or stopped status is not final, because Windows may publish a few
// seconds later.
func (p *Peripheral) waitForAdvertisement(ctx context.Context) (advertisementStatus, error) {
	deadline := time.NewTimer(advertisementStartTimeout)
	defer deadline.Stop()

	status := p.platform.AdvertisementStatus()
	for !status.live() {
		select {
		case <-ctx.Done():
			return status, ctx.Err()
		case <-p.done:
			return status, ErrPeripheralClosed
		case <-p.platform.AdvertisementChanged():
			status = p.platform.AdvertisementStatus()
		case <-time.After(advertisementPollInterval):
			status = p.platform.AdvertisementStatus()
		case <-deadline.C:
			return status, fmt.Errorf("%w: advertisement %s", ErrPeripheralTimeout, status)
		}
	}
	return status, nil
}

// advertiseLoop republishes the service after a stop, an adapter loss or a
// disconnect. It runs until the peripheral context ends.
func (p *Peripheral) advertiseLoop(ctx context.Context) {
	ticker := time.NewTicker(advertisementWatchInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-p.done:
			return
		case <-p.restartCh:
			// A disconnect always republishes the service, even when the
			// status still claims the advertisement is live.
			p.restartAdvertising(ctx)
			continue
		case <-p.platform.AdvertisementChanged():
		case <-ticker.C:
		}
		if !p.live.Load() || p.isClosed() {
			continue
		}
		if p.platform.AdvertisementStatus().live() {
			continue
		}
		p.restartAdvertising(ctx)
	}
}

// restartAdvertising republishes the service after a delay. A failed restart
// leaves the live flag set, so the next tick tries again.
func (p *Peripheral) restartAdvertising(ctx context.Context) {
	if err := waitOrDone(ctx, advertisementRestartDelay); err != nil {
		return
	}
	_ = p.startAdvertising(ctx)
}

// setAdvertisement records the published advertisement. The caller holds
// advertiseMu.
func (p *Peripheral) setAdvertisement(mode advertisementMode, status advertisementStatus, fallback bool) {
	p.advertisement = advertisementView{mode: mode, status: status, fallback: fallback}
}

// advertisementResult returns the last published advertisement.
func (p *Peripheral) advertisementResult() advertisementView {
	p.advertiseMu.Lock()
	defer p.advertiseMu.Unlock()
	return p.advertisement
}

// isClosed reports whether the peripheral ended.
func (p *Peripheral) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// waitOrDone waits for d and reports an ended context.
func waitOrDone(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
