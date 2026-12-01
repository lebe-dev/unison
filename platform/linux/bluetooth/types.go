// Package bluetooth provides the BlueZ bearer of the Bluetooth transport. It
// selects one adapter that provides the GATT and advertising managers, tracks
// its power state, advertises a GATT application for incoming links and uses
// discovery and a GATT client for outgoing ones.
//
// The layer never powers an adapter and never asks BlueZ to pair or bond.
package bluetooth

import "github.com/godbus/dbus/v5"

// D-Bus names of BlueZ and the bus daemon.
const (
	serviceName = "org.bluez"

	ifaceBus                = "org.freedesktop.DBus"
	ifaceObjectManager      = "org.freedesktop.DBus.ObjectManager"
	ifaceProperties         = "org.freedesktop.DBus.Properties"
	ifaceAdapter            = "org.bluez.Adapter1"
	ifaceGattManager        = "org.bluez.GattManager1"
	ifaceAdvertisingManager = "org.bluez.LEAdvertisingManager1"

	pathDBus dbus.ObjectPath = "/org/freedesktop/DBus"
	pathRoot dbus.ObjectPath = "/"
)

// Properties of Adapter1 that the layer reads.
const propPowered = "Powered"

// Signals the layer subscribes to.
const (
	signalOwnerChanged      = ifaceBus + ".NameOwnerChanged"
	signalInterfacesAdded   = ifaceObjectManager + ".InterfacesAdded"
	signalInterfacesRemoved = ifaceObjectManager + ".InterfacesRemoved"
	signalPropertiesChanged = ifaceProperties + ".PropertiesChanged"
)

// Match rules of the subscriptions. The owner rule is limited to org.bluez so
// the daemon does not receive the owner changes of every service.
var matchRules = []string{
	"type='signal',sender='org.freedesktop.DBus',interface='org.freedesktop.DBus',member='NameOwnerChanged',path='/org/freedesktop/DBus',arg0='org.bluez'",
	"type='signal',sender='org.bluez',interface='org.freedesktop.DBus.ObjectManager',member='InterfacesAdded'",
	"type='signal',sender='org.bluez',interface='org.freedesktop.DBus.ObjectManager',member='InterfacesRemoved'",
	"type='signal',sender='org.bluez',interface='org.freedesktop.DBus.Properties',member='PropertiesChanged'",
}

// Short details of an unavailable radio. They never carry a bus path, an HCI
// name or an adapter address.
const (
	detailNoBus      = "the system bus is unavailable"
	detailNoOwner    = "the bluetooth service is not running"
	detailNoAdapter  = "no bluetooth adapter with GATT and advertising"
	detailPermission = "bluetooth permission is denied"
	detailOff        = "bluetooth is off"
	detailNoService  = "the bluetooth service did not answer"
)
