//go:build linux

package bluetooth

import "github.com/godbus/dbus/v5"

// openSystemBus connects to the system bus. A missing bus is reported through
// the radio state, not as a failure of the daemon.
func openSystemBus() (Bus, error) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, err
	}
	return systemBus{conn}, nil
}

// systemBus adapts the system bus connection to Bus.
type systemBus struct{ *dbus.Conn }

// Object returns one remote object of the bus.
func (b systemBus) Object(dest string, path dbus.ObjectPath) Object {
	return b.Conn.Object(dest, path)
}

// AddMatch registers a signal match rule.
func (b systemBus) AddMatch(rule string) error {
	return b.Conn.Object(ifaceBus, pathDBus).Call(ifaceBus+".AddMatch", 0, rule).Err
}

// RemoveMatch removes a signal match rule.
func (b systemBus) RemoveMatch(rule string) error {
	return b.Conn.Object(ifaceBus, pathDBus).Call(ifaceBus+".RemoveMatch", 0, rule).Err
}
