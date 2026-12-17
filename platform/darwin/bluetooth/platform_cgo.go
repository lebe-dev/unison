//go:build darwin && cgo && !btspike

package bluetooth

import (
	"context"
	"time"
)

// Timeouts of the cgo bridge. They bound one call into the platform layer,
// never a whole operation: the caller deadline is applied on top.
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
