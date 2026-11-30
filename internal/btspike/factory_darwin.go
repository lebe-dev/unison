//go:build darwin && cgo && btspike

package btspike

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	darwinbt "github.com/lebe-dev/unison/platform/darwin/bluetooth"
)

// DarwinMeasure describes one probed link of the local controller.
type DarwinMeasure struct {
	// MTU is the effective ATT payload of the link.
	MTU int
	// MaxWrite is the write length the central controller reported.
	MaxWrite int
	// PeerPayload is the ATT payload that the peer announced in its handshake
	// answer.
	PeerPayload int
	// Setup is the time from the start of the scan to the subscription of the
	// downlink characteristic.
	Setup time.Duration
}

// MeasureDarwinLink opens one link and reports what it negotiated.
func MeasureDarwinLink() (DarwinMeasure, error) {
	link, err := darwinbt.Open(context.Background())
	if err != nil {
		return DarwinMeasure{}, err
	}
	defer func() { _ = link.Close() }()
	return DarwinMeasure{
		MTU:         link.MTU(),
		MaxWrite:    link.MaxWrite(),
		PeerPayload: link.PeerPayload(),
		Setup:       link.Setup(),
	}, nil
}

// DarwinFactory returns a factory of real CoreBluetooth links. The caller does
// not choose the ATT payload of a link: the controller negotiates it, so the
// factory opens a link only for the measured payload and reports any other
// request as unavailable. A machine has one radio, so the factory also reports
// a second concurrent link as unavailable.
func DarwinFactory(mtu int) PairFactory {
	var opened atomic.Bool
	return func(requested int) (Pair, error) {
		if requested != mtu {
			return Pair{}, fmt.Errorf("%w: requested %d bytes, the link carries %d", ErrLinkUnavailable, requested, mtu)
		}
		if !opened.CompareAndSwap(false, true) {
			return Pair{}, fmt.Errorf("%w: the local radio runs one link at a time", ErrLinkUnavailable)
		}
		link, err := darwinbt.Open(context.Background())
		if err != nil {
			opened.Store(false)
			return Pair{}, err
		}
		if link.MTU() != mtu {
			_ = link.Close()
			opened.Store(false)
			return Pair{}, fmt.Errorf("btspike: the link now carries %d bytes, not %d", link.MTU(), mtu)
		}
		name := fmt.Sprintf("corebluetooth-%d", nextLinkID.Add(1))
		clock, stopClock := wallClock()
		closeLink := func() {
			stopClock()
			_ = link.Close()
			opened.Store(false)
		}
		client, err := corebt.NewConn(link.Central(), corebt.Addr{ID: name + "-central"},
			corebt.ConnConfig{Peer: corebt.Addr{ID: name + "-peripheral"}})
		if err != nil {
			closeLink()
			return Pair{}, err
		}
		server, err := corebt.NewConn(link.Peripheral(), corebt.Addr{ID: name + "-peripheral"},
			corebt.ConnConfig{Peer: corebt.Addr{ID: name + "-central"}})
		if err != nil {
			_ = client.Close()
			closeLink()
			return Pair{}, err
		}
		return Pair{
			Client: client,
			Server: server,
			Clock:  clock,
			Setup:  link.Setup(),
			Close: func() {
				_ = client.Close()
				_ = server.Close()
				closeLink()
			},
		}, nil
	}
}

// nextLinkID numbers the links of the process.
var nextLinkID atomic.Uint32

// wallClock returns a clock that follows the wall clock of the host and a
// function that stops it. The harness reads the clock of a link, so a hardware
// run reports real elapsed time.
func wallClock() (*Clock, func()) {
	clock := NewClock()
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		last := time.Now()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case now := <-ticker.C:
				clock.Advance(now.Sub(last))
				last = now
			case <-done:
				clock.Advance(time.Since(last))
				return
			}
		}
	}()
	return clock, func() {
		close(done)
		<-finished
	}
}
