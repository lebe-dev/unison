package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// BlueZ interfaces and properties of the central role. The bluez prefix keeps
// these names apart from the peripheral role.
const (
	bluezDevice             = "org.bluez.Device1"
	bluezGattService        = "org.bluez.GattService1"
	bluezGattCharacteristic = "org.bluez.GattCharacteristic1"

	bluezPropAdapter          = "Adapter"
	bluezPropConnected        = "Connected"
	bluezPropServicesResolved = "ServicesResolved"
	bluezPropUUIDs            = "UUIDs"
	bluezPropUUID             = "UUID"
	bluezPropCharacteristics  = "Characteristics"
	bluezPropDevice           = "Device"
	bluezPropValue            = "Value"
)

// Bounds of one central operation.
const (
	probeLifetime     = 10 * time.Second
	readyLifetime     = 10 * time.Second
	readyPoll         = 20 * time.Millisecond
	metadataReadLimit = 3 * time.Second
)

// characteristics holds the resolved objects of the Unison GATT service. The
// paths are internal handles of the session and are never logged or persisted.
type characteristics struct {
	service  dbus.ObjectPath
	metadata dbus.ObjectPath
	uplink   dbus.ObjectPath
	downlink dbus.ObjectPath
	control  dbus.ObjectPath
}

// complete reports whether every characteristic of the bearer was resolved.
func (c characteristics) complete() bool {
	return c.service != "" && c.metadata != "" && c.uplink != "" && c.downlink != "" && c.control != ""
}

// Peer is one open GATT connection with a validated metadata record. The
// object paths stay internal; a caller outside the package reads only the token
// and the metadata.
type Peer struct {
	central  *Central
	bus      Bus
	token    string
	path     dbus.ObjectPath
	chars    characteristics
	metadata corebt.Metadata
}

// Token returns the opaque identity of the peer.
func (p *Peer) Token() string { return p.token }

// Metadata returns the validated metadata record of the peer.
func (p *Peer) Metadata() corebt.Metadata {
	metadata := p.metadata
	metadata.MainTags = append([]corebt.Tag(nil), p.metadata.MainTags...)
	metadata.FriendTags = append([]corebt.Tag(nil), p.metadata.FriendTags...)
	if p.metadata.PairingLocator != nil {
		locator := *p.metadata.PairingLocator
		metadata.PairingLocator = &locator
	}
	return metadata
}

// Disconnect closes the connection and drops the candidate of the peer.
func (p *Peer) Disconnect(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	err := callDevice(ctx, p.bus, p.path, bluezDevice+".Disconnect")
	if p.central != nil {
		p.central.dropCandidate(p.path)
	}
	if errors.Is(err, platformbluetooth.ErrCandidate) {
		return nil
	}
	return err
}

// peerConnection is a connected device with its resolved Unison service and
// validated metadata record.
type peerConnection struct {
	chars    characteristics
	metadata corebt.Metadata
	raw      []byte
}

// readPeer waits for the services of a connected device, resolves the Unison
// service and reads the metadata record. connected reports whether the device
// was connected before the connect call.
func readPeer(ctx context.Context, bus Bus, path dbus.ObjectPath, connected bool) (peerConnection, error) {
	if err := waitReady(ctx, bus, path, connected); err != nil {
		return peerConnection{}, err
	}
	chars, err := resolveCharacteristics(ctx, bus, path)
	if err != nil {
		return peerConnection{}, err
	}
	raw, err := readCharacteristic(ctx, bus, chars.metadata)
	if err != nil {
		return peerConnection{}, err
	}
	metadata, err := corebt.DecodeMetadata(raw)
	if err != nil {
		return peerConnection{}, fmt.Errorf("%w: %w", platformbluetooth.ErrCandidate, err)
	}
	return peerConnection{chars: chars, metadata: metadata, raw: raw}, nil
}

// probeDevice connects to a discovered device, reads its metadata and releases
// the connection again when the probe opened it.
func (c *Central) probeDevice(ctx context.Context, bus Bus, path dbus.ObjectPath) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, probeLifetime)
	defer cancel()

	connected, err := connectDevice(ctx, bus, path)
	if err != nil {
		return nil, err
	}
	if !connected {
		// The device was idle before the probe, so every exit path releases
		// the connection the probe opened.
		defer disconnectDevice(bus, path)
	}
	peer, err := readPeer(ctx, bus, path, connected)
	if err != nil {
		return nil, err
	}
	return peer.raw, nil
}

// connectDevice connects a device when it is not connected already. It reports
// whether the device was connected before the call.
func connectDevice(ctx context.Context, bus Bus, path dbus.ObjectPath) (bool, error) {
	connected, err := deviceBool(ctx, bus, path, bluezPropConnected)
	if err != nil {
		return false, err
	}
	if connected {
		return true, nil
	}
	if err := callDevice(ctx, bus, path, bluezDevice+".Connect"); err != nil {
		return false, err
	}
	return false, nil
}

// waitReady waits for the device to be connected and for its services to be
// resolved. A device that looked connected and then drops reports a lost link.
func waitReady(ctx context.Context, bus Bus, path dbus.ObjectPath, connected bool) error {
	deadline := time.Now().Add(readyLifetime)
	ticker := time.NewTicker(readyPoll)
	defer ticker.Stop()

	for {
		current, err := deviceBool(ctx, bus, path, bluezPropConnected)
		if err != nil {
			return err
		}
		if !current && connected {
			return corebt.ErrLinkLost
		}
		if current {
			connected = true
			resolved, err := deviceBool(ctx, bus, path, bluezPropServicesResolved)
			if err != nil {
				return err
			}
			if resolved {
				return nil
			}
		}
		if !time.Now().Before(deadline) {
			return platformbluetooth.ErrTimeout
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// resolveCharacteristics finds the exact Unison service of a device and its
// metadata, uplink, downlink and control characteristics.
func resolveCharacteristics(ctx context.Context, bus Bus, device dbus.ObjectPath) (characteristics, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	objects, err := managedObjects(ctx, bus)
	if err != nil {
		return characteristics{}, centralFailure(err)
	}
	serviceUUID := corebt.ServiceUUID.String()
	for path, interfaces := range objects {
		service, ok := interfaces[bluezGattService]
		if !ok || !strings.EqualFold(variantString(service[bluezPropUUID]), serviceUUID) {
			continue
		}
		if variantPath(service[bluezPropDevice]) != device {
			continue
		}
		found := characteristics{service: path}
		for _, charPath := range variantPaths(service[bluezPropCharacteristics]) {
			props, ok := objects[charPath][bluezGattCharacteristic]
			if !ok {
				continue
			}
			switch strings.ToLower(variantString(props[bluezPropUUID])) {
			case corebt.MetadataUUID.String():
				found.metadata = charPath
			case corebt.UplinkUUID.String():
				found.uplink = charPath
			case corebt.DownlinkUUID.String():
				found.downlink = charPath
			case corebt.ControlUUID.String():
				found.control = charPath
			}
		}
		if found.complete() {
			return found, nil
		}
	}
	return characteristics{}, fmt.Errorf("%w: no Unison GATT service", platformbluetooth.ErrCandidate)
}

// readCharacteristic reads one characteristic with a short bound.
func readCharacteristic(ctx context.Context, bus Bus, path dbus.ObjectPath) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, metadataReadLimit)
	defer cancel()

	call := bus.Object(serviceName, path).CallWithContext(
		ctx, bluezGattCharacteristic+".ReadValue", 0, map[string]dbus.Variant{})
	if call.Err != nil {
		return nil, centralFailure(call.Err)
	}
	var value []byte
	if err := call.Store(&value); err != nil {
		return nil, centralFailure(err)
	}
	return value, nil
}

// deviceBool reads one boolean property of a device.
func deviceBool(ctx context.Context, bus Bus, path dbus.ObjectPath, name string) (bool, error) {
	variant, err := deviceProperty(ctx, bus, path, name)
	if err != nil {
		return false, err
	}
	value, ok := variant.Value().(bool)
	if !ok {
		return false, fmt.Errorf("%w: %s is not a boolean", corebt.ErrLinkLost, name)
	}
	return value, nil
}

// deviceProperty reads one property of a device with a bounded call.
func deviceProperty(ctx context.Context, bus Bus, path dbus.ObjectPath, name string) (dbus.Variant, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	var variant dbus.Variant
	err := bus.Object(serviceName, path).CallWithContext(
		ctx, ifaceProperties+".Get", 0, bluezDevice, name).Store(&variant)
	if err != nil {
		return dbus.Variant{}, centralFailure(err)
	}
	return variant, nil
}

// callDevice calls one method of a device object.
func callDevice(ctx context.Context, bus Bus, path dbus.ObjectPath, method string) error {
	return centralFailure(bus.Object(serviceName, path).CallWithContext(ctx, method, 0).Err)
}

// disconnectDevice releases the physical connection with a bounded best effort
// call. BlueZ keeps the connection open otherwise and the device stays busy for
// the next session.
func disconnectDevice(bus Bus, path dbus.ObjectPath) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	_ = callDevice(ctx, bus, path, bluezDevice+".Disconnect")
}

// centralFailure maps a BlueZ failure to the error of the port. It never keeps
// the message of the daemon, because BlueZ reports object paths inside it.
func centralFailure(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	name := dbusErrorName(err)
	switch name {
	case "org.bluez.Error.AlreadyConnected":
		return nil
	case "org.bluez.Error.DoesNotExist",
		"org.freedesktop.DBus.Error.UnknownObject",
		"org.freedesktop.DBus.Error.UnknownMethod",
		"org.freedesktop.DBus.Error.UnknownInterface",
		"org.freedesktop.DBus.Error.UnknownProperty",
		"org.freedesktop.DBus.Error.ServiceUnknown",
		"org.freedesktop.DBus.Error.NameHasNoOwner":
		return fmt.Errorf("%w: %s", platformbluetooth.ErrCandidate, name)
	case "org.bluez.Error.InProgress":
		return fmt.Errorf("%w: %s", ports.ErrBluetoothBusy, name)
	case "org.bluez.Error.NotReady":
		return fmt.Errorf("%w: %s", ports.ErrBluetoothOff, name)
	case "org.bluez.Error.NotAuthorized",
		"org.bluez.Error.NotPermitted",
		"org.freedesktop.DBus.Error.AccessDenied",
		"org.freedesktop.DBus.Error.AuthFailed":
		return fmt.Errorf("%w: %s", ports.ErrBluetoothPermission, name)
	}
	return corebt.ErrLinkLost
}

// isTransient reports a failure that keeps the candidate in the cache.
func isTransient(err error) bool {
	return errors.Is(err, ports.ErrBluetoothBusy) ||
		errors.Is(err, platformbluetooth.ErrTimeout) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

// variantString returns the string of a variant.
func variantString(variant dbus.Variant) string {
	value, _ := variant.Value().(string)
	return value
}

// variantPath returns the object path of a variant.
func variantPath(variant dbus.Variant) dbus.ObjectPath {
	value, _ := variant.Value().(dbus.ObjectPath)
	return value
}

// variantPaths returns the object paths of a variant.
func variantPaths(variant dbus.Variant) []dbus.ObjectPath {
	switch value := variant.Value().(type) {
	case []dbus.ObjectPath:
		return value
	case []any:
		paths := make([]dbus.ObjectPath, 0, len(value))
		for _, item := range value {
			if path, ok := item.(dbus.ObjectPath); ok {
				paths = append(paths, path)
			}
		}
		return paths
	default:
		return nil
	}
}
