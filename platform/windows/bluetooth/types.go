package bluetooth

// Config configures the radio. It is shared with the backend constructor.
type Config struct{}

// RadioKind is the kind of a local radio.
type RadioKind uint8

// Radio kinds.
const (
	// RadioKindUnknown is a kind the platform did not report.
	RadioKindUnknown RadioKind = iota
	// RadioKindBluetooth is a Bluetooth radio.
	RadioKindBluetooth
)

// RadioState is the state of a local radio.
type RadioState uint8

// Radio states.
const (
	// RadioStateUnknown is a state the platform did not report.
	RadioStateUnknown RadioState = iota
	// RadioStateOn is a working radio.
	RadioStateOn
	// RadioStateOff is a radio that is switched off.
	RadioStateOff
	// RadioStateDisabled is a radio that the system disabled.
	RadioStateDisabled
)

// String returns the lower case name of the state.
func (s RadioState) String() string {
	switch s {
	case RadioStateOn:
		return "on"
	case RadioStateOff:
		return "off"
	case RadioStateDisabled:
		return "disabled"
	default:
		return "unknown"
	}
}

// Access is the access state the system reports for radio operations.
type Access uint8

// Access states.
const (
	// AccessUnknown is an access state the system did not report.
	AccessUnknown Access = iota
	// AccessAllowed allows radio operations.
	AccessAllowed
	// AccessDeniedByUser is a denial the user made.
	AccessDeniedByUser
	// AccessDeniedBySystem is a denial the system made.
	AccessDeniedBySystem
)

// Roles are the Bluetooth Low Energy roles an adapter supports.
type Roles struct {
	// LowEnergy reports Bluetooth Low Energy support.
	LowEnergy bool
	// Central reports the central role.
	Central bool
	// Peripheral reports the peripheral role.
	Peripheral bool
}
