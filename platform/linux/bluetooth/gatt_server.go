package bluetooth

import (
	"bytes"
	"errors"
	"fmt"
	"sync"

	"github.com/godbus/dbus/v5"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// Object paths of the local GATT application. They stay stable for the life of
// one peripheral, so a metadata update never re-registers the application.
const (
	peripheralRootPath          dbus.ObjectPath = "/com/unison/bluetooth"
	peripheralServicePath       dbus.ObjectPath = peripheralRootPath + "/service0"
	peripheralMetadataPath      dbus.ObjectPath = peripheralServicePath + "/metadata"
	peripheralUplinkPath        dbus.ObjectPath = peripheralServicePath + "/uplink"
	peripheralDownlinkPath      dbus.ObjectPath = peripheralServicePath + "/downlink"
	peripheralControlPath       dbus.ObjectPath = peripheralServicePath + "/control"
	peripheralAdvertisementPath dbus.ObjectPath = peripheralRootPath + "/advertisement0"
)

// Interfaces of the local GATT application and of the remote device objects.
const (
	peripheralIfaceService        = "org.bluez.GattService1"
	peripheralIfaceCharacteristic = "org.bluez.GattCharacteristic1"
	peripheralIfaceAdvertisement  = "org.bluez.LEAdvertisement1"
	peripheralIfaceDevice         = "org.bluez.Device1"
)

// Properties of the local GATT application and of the remote device objects.
const (
	peripheralPropUUID            = "UUID"
	peripheralPropPrimary         = "Primary"
	peripheralPropCharacteristics = "Characteristics"
	peripheralPropService         = "Service"
	peripheralPropFlags           = "Flags"
	peripheralPropValue           = "Value"
	peripheralPropNotifying       = "Notifying"
	peripheralPropType            = "Type"
	peripheralPropServiceUUIDs    = "ServiceUUIDs"
	peripheralPropConnected       = "Connected"
)

// Option keys of a characteristic call.
const (
	peripheralKeyOffset = "offset"
	peripheralKeyMTU    = "mtu"
	peripheralKeyDevice = "device"
	peripheralKeyType   = "type"
)

// Write types of a characteristic call.
const (
	peripheralWriteCommand = "command"
	peripheralWriteRequest = "request"
)

// BlueZ errors of a characteristic call.
const (
	peripheralErrInvalidArguments = "org.bluez.Error.InvalidArguments"
	peripheralErrInvalidOffset    = "org.bluez.Error.InvalidOffset"
	peripheralErrNotPermitted     = "org.bluez.Error.NotPermitted"
	peripheralErrNotSupported     = "org.bluez.Error.NotSupported"
	peripheralErrNotAuthorized    = "org.bluez.Error.NotAuthorized"
	peripheralErrFailed           = "org.bluez.Error.Failed"
)

// PeripheralCharacteristic identifies one characteristic of the service.
type PeripheralCharacteristic uint8

// Characteristics of the local service.
const (
	PeripheralMetadata PeripheralCharacteristic = iota + 1
	PeripheralUplink
	PeripheralDownlink
	PeripheralControl
)

// peripheralCharacteristics is the fixed order of the service characteristics.
var peripheralCharacteristics = [...]PeripheralCharacteristic{
	PeripheralMetadata,
	PeripheralUplink,
	PeripheralDownlink,
	PeripheralControl,
}

// path returns the object path of the characteristic.
func (c PeripheralCharacteristic) path() dbus.ObjectPath {
	switch c {
	case PeripheralMetadata:
		return peripheralMetadataPath
	case PeripheralUplink:
		return peripheralUplinkPath
	case PeripheralDownlink:
		return peripheralDownlinkPath
	case PeripheralControl:
		return peripheralControlPath
	default:
		return ""
	}
}

// uuid returns the project owned UUID of the characteristic.
func (c PeripheralCharacteristic) uuid() string {
	switch c {
	case PeripheralMetadata:
		return corebt.MetadataUUID.String()
	case PeripheralUplink:
		return corebt.UplinkUUID.String()
	case PeripheralDownlink:
		return corebt.DownlinkUUID.String()
	case PeripheralControl:
		return corebt.ControlUUID.String()
	default:
		return ""
	}
}

// flags returns the GATT flags of the characteristic.
func (c PeripheralCharacteristic) flags() []string {
	switch c {
	case PeripheralMetadata:
		return []string{"read", "indicate"}
	case PeripheralUplink:
		return []string{"write-without-response"}
	case PeripheralDownlink:
		return []string{"notify"}
	case PeripheralControl:
		return []string{"write", "indicate"}
	default:
		return nil
	}
}

// readable reports whether a central may read the characteristic.
func (c PeripheralCharacteristic) readable() bool { return c == PeripheralMetadata }

// writable reports whether a central may write the characteristic.
func (c PeripheralCharacteristic) writable() bool {
	return c == PeripheralUplink || c == PeripheralControl
}

// notifiable reports whether the characteristic supports notifications.
func (c PeripheralCharacteristic) notifiable() bool {
	return c == PeripheralDownlink || c == PeripheralControl
}

// peripheralServer serves the object tree of one GATT application.
type peripheralServer struct {
	bus PeripheralBus

	mu       sync.Mutex
	metadata []byte
	chars    map[PeripheralCharacteristic]*peripheralCharacteristic

	onWrite func(kind PeripheralCharacteristic, value []byte, mtu int, device dbus.ObjectPath) *dbus.Error
}

// peripheralCharacteristic is the local state of one characteristic.
type peripheralCharacteristic struct {
	value     []byte
	notifying bool
}

// newPeripheralServer returns a server with the initial metadata record.
func newPeripheralServer(bus PeripheralBus, metadata []byte) *peripheralServer {
	server := &peripheralServer{
		bus:      bus,
		metadata: bytes.Clone(metadata),
		chars:    make(map[PeripheralCharacteristic]*peripheralCharacteristic, len(peripheralCharacteristics)),
	}
	for _, kind := range peripheralCharacteristics {
		char := &peripheralCharacteristic{}
		if kind == PeripheralMetadata {
			char.value = bytes.Clone(metadata)
		}
		server.chars[kind] = char
	}
	return server
}

// metadataValue returns a copy of the current metadata record.
func (s *peripheralServer) metadataValue() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Clone(s.metadata)
}

// export serves the object tree on the bus.
func (s *peripheralServer) export() error {
	if s.bus == nil {
		return ErrPeripheralBus
	}
	if err := s.bus.ExportAll(&peripheralObjectManager{server: s}, peripheralRootPath, ifaceObjectManager); err != nil {
		return err
	}
	service := &peripheralProperties{iface: peripheralIfaceService, get: s.serviceProperties}
	if err := s.bus.ExportAll(service, peripheralServicePath, ifaceProperties); err != nil {
		return err
	}
	for _, kind := range peripheralCharacteristics {
		object := &peripheralCharacteristicObject{server: s, kind: kind}
		if err := s.bus.ExportAll(object, kind.path(), peripheralIfaceCharacteristic); err != nil {
			return err
		}
		properties := &peripheralProperties{
			iface: peripheralIfaceCharacteristic,
			get:   func() map[string]dbus.Variant { return s.characteristicProperties(kind) },
		}
		if err := s.bus.ExportAll(properties, kind.path(), ifaceProperties); err != nil {
			return err
		}
	}
	return nil
}

// unexport removes the object tree from the bus.
func (s *peripheralServer) unexport() {
	if s.bus == nil {
		return
	}
	_ = s.bus.ExportAll(nil, peripheralRootPath, ifaceObjectManager)
	_ = s.bus.ExportAll(nil, peripheralServicePath, ifaceProperties)
	for _, kind := range peripheralCharacteristics {
		_ = s.bus.ExportAll(nil, kind.path(), peripheralIfaceCharacteristic)
		_ = s.bus.ExportAll(nil, kind.path(), ifaceProperties)
	}
}

// managedObjects returns the object tree of the application.
func (s *peripheralServer) managedObjects() map[dbus.ObjectPath]map[string]map[string]dbus.Variant {
	objects := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{
		peripheralServicePath: {
			peripheralIfaceService: s.serviceProperties(),
		},
	}
	for _, kind := range peripheralCharacteristics {
		objects[kind.path()] = map[string]map[string]dbus.Variant{
			peripheralIfaceCharacteristic: s.characteristicProperties(kind),
		}
	}
	return objects
}

// serviceProperties returns the properties of the service object.
func (s *peripheralServer) serviceProperties() map[string]dbus.Variant {
	paths := make([]dbus.ObjectPath, 0, len(peripheralCharacteristics))
	for _, kind := range peripheralCharacteristics {
		paths = append(paths, kind.path())
	}
	return map[string]dbus.Variant{
		peripheralPropUUID:            dbus.MakeVariant(corebt.ServiceUUID.String()),
		peripheralPropPrimary:         dbus.MakeVariant(true),
		peripheralPropCharacteristics: dbus.MakeVariant(paths),
	}
}

// characteristicProperties returns the properties of one characteristic object.
func (s *peripheralServer) characteristicProperties(kind PeripheralCharacteristic) map[string]dbus.Variant {
	s.mu.Lock()
	char := s.chars[kind]
	value := bytes.Clone(char.value)
	notifying := char.notifying
	s.mu.Unlock()
	return map[string]dbus.Variant{
		peripheralPropUUID:      dbus.MakeVariant(kind.uuid()),
		peripheralPropService:   dbus.MakeVariant(peripheralServicePath),
		peripheralPropFlags:     dbus.MakeVariant(kind.flags()),
		peripheralPropValue:     dbus.MakeVariant(value),
		peripheralPropNotifying: dbus.MakeVariant(notifying),
	}
}

// read returns the value of a readable characteristic with the offset applied.
func (s *peripheralServer) read(kind PeripheralCharacteristic, options map[string]dbus.Variant) ([]byte, *dbus.Error) {
	if !kind.readable() {
		return nil, peripheralError(peripheralErrNotPermitted, "the characteristic is not readable")
	}
	if _, err := peripheralOptionDevice(options); err != nil {
		return nil, err
	}
	if _, err := peripheralOptionMTU(options); err != nil {
		return nil, err
	}
	offset, err := peripheralOptionOffset(options)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	value := bytes.Clone(s.metadata)
	s.mu.Unlock()

	if int(offset) > len(value) {
		return nil, peripheralError(peripheralErrInvalidOffset, "the offset is beyond the value")
	}
	return value[offset:], nil
}

// write accepts one value of a writable characteristic.
func (s *peripheralServer) write(kind PeripheralCharacteristic, value []byte, options map[string]dbus.Variant) *dbus.Error {
	if !kind.writable() {
		return peripheralError(peripheralErrNotPermitted, "the characteristic is not writable")
	}
	device, err := peripheralOptionDevice(options)
	if err != nil {
		return err
	}
	mtu, err := peripheralOptionMTU(options)
	if err != nil {
		return err
	}
	if _, err := peripheralOptionWriteType(options); err != nil {
		return err
	}
	offset, err := peripheralOptionOffset(options)
	if err != nil {
		return err
	}
	if offset != 0 {
		return peripheralError(peripheralErrInvalidOffset, "the characteristic does not accept an offset")
	}
	if len(value) == 0 {
		return peripheralError(peripheralErrInvalidArguments, "the value is empty")
	}
	if len(value) > corebt.MaxMTU {
		return peripheralError(peripheralErrInvalidArguments, fmt.Sprintf("the value of %d bytes exceeds the ATT payload limit", len(value)))
	}
	if s.onWrite == nil {
		return peripheralError(peripheralErrFailed, "the peripheral is not running")
	}
	return s.onWrite(kind, bytes.Clone(value), mtu, device)
}

// setNotify starts or stops the notifications of a characteristic.
func (s *peripheralServer) setNotify(kind PeripheralCharacteristic, enabled bool) *dbus.Error {
	if !kind.notifiable() {
		return peripheralError(peripheralErrNotSupported, "the characteristic has no notifications")
	}
	s.mu.Lock()
	s.chars[kind].notifying = enabled
	s.mu.Unlock()
	return nil
}

// subscribed reports whether a central subscribed the characteristic.
func (s *peripheralServer) subscribed(kind PeripheralCharacteristic) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	char, ok := s.chars[kind]
	return ok && char.notifying
}

// send stores the value of a notifying characteristic and emits it. BlueZ
// delivers the value to every central subscribed to the characteristic.
func (s *peripheralServer) send(kind PeripheralCharacteristic, value []byte) error {
	if !kind.notifiable() {
		return fmt.Errorf("%w: the characteristic has no notifications", ErrPeripheralValue)
	}
	if len(value) == 0 || len(value) > corebt.MaxMTU {
		return fmt.Errorf("%w: value of %d bytes", ErrPeripheralValue, len(value))
	}
	stored := bytes.Clone(value)

	s.mu.Lock()
	char := s.chars[kind]
	if !char.notifying {
		s.mu.Unlock()
		return ErrPeripheralNotSubscribed
	}
	char.value = stored
	s.mu.Unlock()

	return s.bus.Emit(kind.path(), signalPropertiesChanged,
		peripheralIfaceCharacteristic,
		map[string]dbus.Variant{peripheralPropValue: dbus.MakeVariant(stored)},
		[]string{},
	)
}

// setMetadata replaces the metadata record and emits the new value.
func (s *peripheralServer) setMetadata(metadata []byte) error {
	if len(metadata) > corebt.MaxMetadataSize {
		return fmt.Errorf("%w: metadata of %d bytes", ErrPeripheralMetadata, len(metadata))
	}
	stored := bytes.Clone(metadata)

	s.mu.Lock()
	changed := !bytes.Equal(s.metadata, stored)
	s.metadata = stored
	s.chars[PeripheralMetadata].value = bytes.Clone(stored)
	s.mu.Unlock()

	if !changed {
		return nil
	}
	return s.bus.Emit(peripheralMetadataPath, signalPropertiesChanged,
		peripheralIfaceCharacteristic,
		map[string]dbus.Variant{peripheralPropValue: dbus.MakeVariant(stored)},
		[]string{},
	)
}

// peripheralObjectManager serves the object tree of the application.
type peripheralObjectManager struct {
	server *peripheralServer
}

// GetManagedObjects returns the application objects.
func (m *peripheralObjectManager) GetManagedObjects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, *dbus.Error) {
	return m.server.managedObjects(), nil
}

// peripheralProperties serves the properties of one local object.
type peripheralProperties struct {
	iface string
	get   func() map[string]dbus.Variant
}

// Get returns one property.
func (p *peripheralProperties) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	props, err := p.all(iface)
	if err != nil {
		return dbus.Variant{}, err
	}
	variant, ok := props[name]
	if !ok {
		return dbus.Variant{}, peripheralError("org.freedesktop.DBus.Error.UnknownProperty", "no such property")
	}
	return variant, nil
}

// GetAll returns the properties of the interface.
func (p *peripheralProperties) GetAll(iface string) (map[string]dbus.Variant, *dbus.Error) {
	return p.all(iface)
}

// Set refuses a property write. The values of the application are read only.
func (p *peripheralProperties) Set(_, _ string, _ dbus.Variant) *dbus.Error {
	return peripheralError("org.freedesktop.DBus.Error.PropertyReadOnly", "the property is read only")
}

// all returns the properties of the interface.
func (p *peripheralProperties) all(iface string) (map[string]dbus.Variant, *dbus.Error) {
	if iface != p.iface {
		return nil, peripheralError("org.freedesktop.DBus.Error.UnknownInterface", "no such interface")
	}
	return p.get(), nil
}

// peripheralCharacteristicObject serves one characteristic.
type peripheralCharacteristicObject struct {
	server *peripheralServer
	kind   PeripheralCharacteristic
}

// ReadValue returns the value with the requested offset.
func (c *peripheralCharacteristicObject) ReadValue(options map[string]dbus.Variant) ([]byte, *dbus.Error) {
	return c.server.read(c.kind, options)
}

// WriteValue accepts a value written by a central.
func (c *peripheralCharacteristicObject) WriteValue(value []byte, options map[string]dbus.Variant) *dbus.Error {
	return c.server.write(c.kind, value, options)
}

// StartNotify marks the characteristic as subscribed.
func (c *peripheralCharacteristicObject) StartNotify() *dbus.Error {
	return c.server.setNotify(c.kind, true)
}

// StopNotify marks the characteristic as unsubscribed.
func (c *peripheralCharacteristicObject) StopNotify() *dbus.Error {
	return c.server.setNotify(c.kind, false)
}

// peripheralOptionOffset returns the offset of a characteristic call.
func peripheralOptionOffset(options map[string]dbus.Variant) (uint16, *dbus.Error) {
	variant, ok := options[peripheralKeyOffset]
	if !ok {
		return 0, nil
	}
	offset, ok := variant.Value().(uint16)
	if !ok {
		return 0, peripheralError(peripheralErrInvalidArguments, "the offset option is not a uint16")
	}
	return offset, nil
}

// peripheralOptionMTU returns the ATT payload of a characteristic call. The
// option reports the ATT MTU, so the payload is three bytes smaller.
func peripheralOptionMTU(options map[string]dbus.Variant) (int, *dbus.Error) {
	variant, ok := options[peripheralKeyMTU]
	if !ok {
		return corebt.MinMTU, nil
	}
	mtu, ok := variant.Value().(uint16)
	if !ok {
		return 0, peripheralError(peripheralErrInvalidArguments, "the mtu option is not a uint16")
	}
	return peripheralClampMTU(int(mtu) - 3), nil
}

// peripheralOptionDevice returns the device of a characteristic call.
func peripheralOptionDevice(options map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	variant, ok := options[peripheralKeyDevice]
	if !ok {
		return "", peripheralError(peripheralErrInvalidArguments, "the device option is missing")
	}
	device, ok := variant.Value().(dbus.ObjectPath)
	if !ok || !device.IsValid() {
		return "", peripheralError(peripheralErrInvalidArguments, "the device option is not an object path")
	}
	return device, nil
}

// peripheralOptionWriteType returns the write type of a characteristic call.
func peripheralOptionWriteType(options map[string]dbus.Variant) (string, *dbus.Error) {
	variant, ok := options[peripheralKeyType]
	if !ok {
		return peripheralWriteCommand, nil
	}
	writeType, ok := variant.Value().(string)
	if !ok {
		return "", peripheralError(peripheralErrInvalidArguments, "the type option is not a string")
	}
	switch writeType {
	case peripheralWriteCommand, peripheralWriteRequest:
		return writeType, nil
	default:
		return "", peripheralError(peripheralErrInvalidArguments, "the write type is not supported")
	}
}

// peripheralClampMTU keeps the ATT payload inside the frozen range.
func peripheralClampMTU(mtu int) int {
	switch {
	case mtu < corebt.MinMTU:
		return corebt.MinMTU
	case mtu > corebt.MaxMTU:
		return corebt.MaxMTU
	default:
		return mtu
	}
}

// peripheralError returns a BlueZ error with a short message. The message never
// carries a bus path or a hardware address.
func peripheralError(name, message string) *dbus.Error {
	return dbus.NewError(name, []any{message})
}

// peripheralDBusError reports a failed registration call. A BlueZ error keeps
// only its name, because its body may quote a bus path.
func peripheralDBusError(err error) error {
	var dbusErr *dbus.Error
	if errors.As(err, &dbusErr) {
		return fmt.Errorf("bluetooth: bus call failed: %s", dbusErr.Name)
	}
	return fmt.Errorf("bluetooth: %w", err)
}
