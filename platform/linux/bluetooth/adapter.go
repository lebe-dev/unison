package bluetooth

import (
	"sort"
	"strconv"
	"strings"

	"github.com/godbus/dbus/v5"
)

// Adapter is the selected BlueZ adapter. Its object path is an internal handle
// that callers use for calls on the adapter; it must not be logged or
// persisted.
type Adapter struct {
	path    dbus.ObjectPath
	powered bool
}

// Valid reports whether an adapter is selected.
func (a Adapter) Valid() bool { return a.path != "" }

// Path returns the D-Bus object path of the adapter.
func (a Adapter) Path() dbus.ObjectPath { return a.path }

// Powered reports the power state of the adapter from the last read.
func (a Adapter) Powered() bool { return a.powered }

// Object returns the D-Bus object of the adapter.
func (a Adapter) Object(bus Bus) Object {
	if bus == nil || !a.Valid() {
		return nil
	}
	return bus.Object(serviceName, a.path)
}

// adapterInfo is one complete adapter of the managed objects.
type adapterInfo struct {
	path    dbus.ObjectPath
	name    string
	powered bool
}

// hasManagers reports whether an object provides the interfaces the bearer
// needs.
func hasManagers(interfaces map[string]map[string]dbus.Variant) bool {
	for _, name := range []string{ifaceAdapter, ifaceGattManager, ifaceAdvertisingManager} {
		if _, ok := interfaces[name]; !ok {
			return false
		}
	}
	return true
}

// adapterPowered reads the power state of a managed adapter object.
func adapterPowered(interfaces map[string]map[string]dbus.Variant) bool {
	props, ok := interfaces[ifaceAdapter]
	if !ok {
		return false
	}
	variant, ok := props[propPowered]
	if !ok {
		return false
	}
	powered, _ := variant.Value().(bool)
	return powered
}

// adapterName returns the last segment of an object path, for example hci0.
func adapterName(path dbus.ObjectPath) string {
	text := string(path)
	if i := strings.LastIndexByte(text, '/'); i >= 0 {
		return text[i+1:]
	}
	return text
}

// hciIndex returns the numeric part of an hciN name.
func hciIndex(name string) (int, bool) {
	if !strings.HasPrefix(name, "hci") {
		return 0, false
	}
	index, err := strconv.Atoi(name[len("hci"):])
	if err != nil {
		return 0, false
	}
	return index, true
}

// selectAdapter returns the adapter to use. Only objects with the adapter,
// GATT and advertising interfaces qualify. A powered adapter wins over an
// unpowered one, the preferred name wins inside the same power state, and the
// lowest HCI index breaks the remaining ties.
func selectAdapter(objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant, preferred string) (adapterInfo, bool) {
	complete := make([]adapterInfo, 0, len(objects))
	for objectPath, interfaces := range objects {
		if !hasManagers(interfaces) {
			continue
		}
		complete = append(complete, adapterInfo{
			path:    objectPath,
			name:    adapterName(objectPath),
			powered: adapterPowered(interfaces),
		})
	}
	if len(complete) == 0 {
		return adapterInfo{}, false
	}
	sort.Slice(complete, func(i, j int) bool { return lessAdapter(complete[i], complete[j]) })
	if complete[0].powered {
		for _, adapter := range complete {
			if !adapter.powered {
				break
			}
			if matchesPreferred(adapter, preferred) {
				return adapter, true
			}
		}
		return complete[0], true
	}
	for _, adapter := range complete {
		if matchesPreferred(adapter, preferred) {
			return adapter, true
		}
	}
	return complete[0], true
}

// lessAdapter orders powered adapters first, then by HCI index, then by name.
func lessAdapter(a, b adapterInfo) bool {
	if a.powered != b.powered {
		return a.powered
	}
	aIndex, aOK := hciIndex(a.name)
	bIndex, bOK := hciIndex(b.name)
	if aOK && bOK && aIndex != bIndex {
		return aIndex < bIndex
	}
	return a.name < b.name
}

// matchesPreferred reports whether an adapter carries the configured name or
// its full object path.
func matchesPreferred(adapter adapterInfo, preferred string) bool {
	if preferred == "" {
		return false
	}
	return preferred == adapter.name || preferred == string(adapter.path)
}
