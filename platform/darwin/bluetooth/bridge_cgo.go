//go:build darwin && cgo && !btspike

package bluetooth

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework CoreBluetooth -framework Foundation
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"context"
	"runtime"
	"time"
	"unsafe"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

// darwinPlatform is the CoreBluetooth radio of the build.
type darwinPlatform struct{}

// newPlatform returns the CoreBluetooth radio of the process.
func newPlatform() platform { return darwinPlatform{} }

// State returns the state of the central and the peripheral manager.
func (darwinPlatform) State() ports.BluetoothState {
	var central, peripheral C.int
	C.unbtp_state(&central, &peripheral)
	return stateFromBridge(int(central), int(peripheral))
}

// Open starts a radio session and waits until both managers are ready.
func (darwinPlatform) Open(ctx context.Context, cfg platformConfig) (platformSession, error) {
	timeout := boundedDeadline(ctx, openTimeout)
	if timeout <= 0 {
		return nil, context.DeadlineExceeded
	}
	status := C.unbtp_open(pointer(cfg.Metadata), C.int(len(cfg.Metadata)), cbool(cfg.Advertise), C.int(sliceMillis(timeout)))
	runtime.KeepAlive(cfg.Metadata)
	if err := statusError(int(status)); err != nil {
		return nil, err
	}
	return &darwinSession{}, nil
}

// darwinSession drives the bridge session.
type darwinSession struct{}

// SetMetadata replaces the metadata record of the session.
func (s *darwinSession) SetMetadata(metadata []byte) error {
	status := C.unbtp_set_metadata(pointer(metadata), C.int(len(metadata)))
	runtime.KeepAlive(metadata)
	return statusError(int(status))
}

// StartScan starts the discovery of the service.
func (s *darwinSession) StartScan() error { return statusError(int(C.unbtp_scan_start())) }

// StopScan stops the discovery of the service.
func (s *darwinSession) StopScan() error { return statusError(int(C.unbtp_scan_stop())) }

// NextCandidate returns one candidate or errTimeout.
func (s *darwinSession) NextCandidate(wait time.Duration) (candidate, error) {
	id := make([]byte, 32)
	metadata := make([]byte, corebt.MaxMetadataSize)
	var length C.int
	status := C.unbtp_next_candidate(
		(*C.char)(unsafe.Pointer(&id[0])), C.int(len(id)),
		unsafe.Pointer(&metadata[0]), C.int(len(metadata)), &length,
		C.int(sliceMillis(wait)),
	)
	if err := statusError(int(status)); err != nil {
		return candidate{}, err
	}
	return candidate{
		id:       C.GoString((*C.char)(unsafe.Pointer(&id[0]))),
		metadata: C.GoBytes(unsafe.Pointer(&metadata[0]), length),
	}, nil
}

// Connect opens a link to a candidate.
func (s *darwinSession) Connect(ctx context.Context, id string) (platformLink, error) {
	timeout := boundedDeadline(ctx, connectTimeout)
	if timeout <= 0 {
		return nil, context.DeadlineExceeded
	}
	cID := C.CString(id)
	defer C.free(unsafe.Pointer(cID))

	var handle, mtu C.int
	status := C.unbtp_connect(cID, C.int(sliceMillis(timeout)), &handle, &mtu)
	if err := statusError(int(status)); err != nil {
		return nil, err
	}
	return &darwinLink{handle: int(handle), id: id, mtu: int(mtu)}, nil
}

// Accept returns one link a peer opened or errTimeout.
func (s *darwinSession) Accept(wait time.Duration) (platformLink, error) {
	id := make([]byte, 32)
	var handle, mtu C.int
	status := C.unbtp_accept(C.int(sliceMillis(wait)), (*C.char)(unsafe.Pointer(&id[0])), C.int(len(id)), &handle, &mtu)
	if err := statusError(int(status)); err != nil {
		return nil, err
	}
	return &darwinLink{
		handle: int(handle),
		id:     C.GoString((*C.char)(unsafe.Pointer(&id[0]))),
		mtu:    int(mtu),
	}, nil
}

// Close stops the session and every link of it.
func (s *darwinSession) Close() error {
	C.unbtp_close()
	return nil
}

// darwinLink is one GATT connection of the bridge.
type darwinLink struct {
	handle int
	id     string
	mtu    int
}

// darwinLink implements the platform link.
var _ platformLink = (*darwinLink)(nil)

// ID returns the stable in-process identity of the peer.
func (l *darwinLink) ID() string { return l.id }

// MTU returns the ATT payload the bridge negotiated.
func (l *darwinLink) MTU() int { return l.mtu }

// ReadFragment returns the next fragment of the link.
func (l *darwinLink) ReadFragment(ctx context.Context) ([]byte, error) {
	buf := make([]byte, corebt.MaxMTU)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := C.unbtp_link_read(C.int(l.handle), unsafe.Pointer(&buf[0]), C.int(len(buf)), C.int(sliceMillis(readSlice)))
		switch {
		case n > 0:
			return buf[:int(n)], nil
		case n == C.UNBTP_ERR_TIMEOUT:
			continue
		default:
			return nil, statusError(int(n))
		}
	}
}

// WriteFragment sends one fragment and waits for room at the controller.
func (l *darwinLink) WriteFragment(ctx context.Context, fragment []byte) error {
	if len(fragment) == 0 {
		return corebt.ErrShortFragment
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		status := C.unbtp_link_write(C.int(l.handle), unsafe.Pointer(&fragment[0]), C.int(len(fragment)), C.int(sliceMillis(writeSlice)))
		runtime.KeepAlive(fragment)
		switch status {
		case C.UNBTP_OK:
			return nil
		case C.UNBTP_ERR_TIMEOUT:
			continue
		default:
			return statusError(int(status))
		}
	}
}

// Close closes the link.
func (l *darwinLink) Close() error {
	C.unbtp_link_close(C.int(l.handle))
	return nil
}

// bridgeStatusCodes returns the result codes of the C header.
func bridgeStatusCodes() [8]int {
	return [8]int{
		int(C.UNBTP_OK),
		int(C.UNBTP_ERR_CLOSED),
		int(C.UNBTP_ERR_TIMEOUT),
		int(C.UNBTP_ERR_BUSY),
		int(C.UNBTP_ERR_OFF),
		int(C.UNBTP_ERR_PERMISSION),
		int(C.UNBTP_ERR_UNSUPPORTED),
		int(C.UNBTP_ERR_LINK),
	}
}

// bridgeStateCodes returns the manager state codes of the C header.
func bridgeStateCodes() [6]int {
	return [6]int{
		int(C.UNBTP_STATE_UNKNOWN),
		int(C.UNBTP_STATE_OFF),
		int(C.UNBTP_STATE_ON),
		int(C.UNBTP_STATE_UNSUPPORTED),
		int(C.UNBTP_STATE_UNAUTHORIZED),
		int(C.UNBTP_STATE_RESETTING),
	}
}

// bridgeUUIDs returns the GATT identifiers of the C header.
func bridgeUUIDs() [5]string {
	return [5]string{
		C.UNBTP_SERVICE_UUID,
		C.UNBTP_METADATA_UUID,
		C.UNBTP_UPLINK_UUID,
		C.UNBTP_DOWNLINK_UUID,
		C.UNBTP_CONTROL_UUID,
	}
}

// pointer returns the data pointer of a byte slice, or nil for an empty slice.
func pointer(data []byte) unsafe.Pointer {
	if len(data) == 0 {
		return nil
	}
	return unsafe.Pointer(&data[0])
}

// cbool converts a Go bool to a C int.
func cbool(value bool) C.int {
	if value {
		return 1
	}
	return 0
}

// Timeouts of one bridge call, in the order of the calls.
const (
	// openTimeout bounds the start of the two managers and the first
	// advertisement.
	openTimeout = 10 * time.Second
	// connectTimeout bounds the GATT setup of one outgoing link.
	connectTimeout = 15 * time.Second
	// readSlice is how long one read waits for a fragment before the caller
	// checks its context.
	readSlice = 250 * time.Millisecond
	// writeSlice is how long one write waits for room at the controller.
	writeSlice = 500 * time.Millisecond
)

// boundedDeadline returns the call timeout for an operation, shortened by the
// caller deadline when there is one.
func boundedDeadline(ctx context.Context, limit time.Duration) time.Duration {
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			if left := time.Until(deadline); left < limit {
				limit = left
			}
		}
	}
	if limit <= 0 {
		return 0
	}
	return limit
}

// sliceMillis rounds a duration up to at least one millisecond for the bridge,
// which counts its waits in milliseconds.
func sliceMillis(d time.Duration) int {
	ms := (d + time.Millisecond - 1) / time.Millisecond
	if ms < 1 {
		return 1
	}
	return int(ms)
}
