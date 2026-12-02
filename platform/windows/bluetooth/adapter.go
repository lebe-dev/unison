package bluetooth

// Adapter is a narrow view of one local Bluetooth adapter. The implementation
// owns its native handle and returns plain values only.
type Adapter interface {
	// Roles returns the protocol roles the adapter supports.
	Roles() Roles
	// Close releases the adapter.
	Close() error
}

// RadioDevice is a narrow view of one local radio. The implementation owns its
// native handle and returns plain values only.
type RadioDevice interface {
	// State returns the last state read from the radio.
	State() RadioState
	// Close releases the radio.
	Close() error
}

// Device is one adapter graph read from the platform: the default adapter and
// the Bluetooth radios in enumeration order. The implementation owns the native
// handles.
type Device interface {
	// Adapter returns the default adapter, or nil when it is absent.
	Adapter() Adapter
	// Radios returns the Bluetooth radios in enumeration order.
	Radios() []RadioDevice
	// Close releases the adapter and the radios.
	Close() error
}

// adapterInfo is the plain state of an adapter.
type adapterInfo struct {
	present bool
	roles   Roles
}

// radioInfo is the plain state of a selected radio.
type radioInfo struct {
	present bool
	index   int
	kind    RadioKind
	state   RadioState
}

// snapshot is one plain read of the platform. It carries no handle.
type snapshot struct {
	adapter adapterInfo
	radio   radioInfo
	access  Access
}

// snapshotDevices reads a device graph into plain values and selects the radio
// deterministically. The default adapter is the first adapter of the graph. A
// working radio wins over one that is off, so a removed radio fails over to the
// next Bluetooth radio of the enumeration.
func snapshotDevices(devices []Device) (snapshot, RadioDevice) {
	var (
		snap        snapshot
		selected    RadioDevice
		chosen      radioInfo
		haveChosen  bool
		index       int
		haveAdapter bool
	)
	for _, device := range devices {
		if device == nil {
			continue
		}
		if adapter := device.Adapter(); adapter != nil && !haveAdapter {
			snap.adapter = adapterInfo{present: true, roles: adapter.Roles()}
			haveAdapter = true
		}
		for _, radio := range device.Radios() {
			if radio == nil {
				continue
			}
			info := radioInfo{
				present: true,
				index:   index,
				kind:    RadioKindBluetooth,
				state:   radio.State(),
			}
			index++
			if !haveChosen || radioRank(info.state) > radioRank(chosen.state) {
				chosen = info
				selected = radio
				haveChosen = true
			}
		}
	}
	if haveChosen {
		snap.radio = chosen
	}
	return snap, selected
}

// radioRank orders radio states for deterministic failover: a working radio
// wins over one that is off, and a known state wins over an unknown one.
func radioRank(state RadioState) int {
	switch state {
	case RadioStateOn:
		return 3
	case RadioStateOff, RadioStateDisabled:
		return 2
	default:
		return 0
	}
}

// closeDevices releases every device of a graph.
func closeDevices(devices []Device) {
	for _, device := range devices {
		if device != nil {
			_ = device.Close()
		}
	}
}
