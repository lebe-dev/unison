//go:build !linux

package bluetooth

import "errors"

// openSystemBus reports that this platform has no system bus.
func openSystemBus() (Bus, error) {
	return nil, errors.New("bluetooth: no system bus on this platform")
}
