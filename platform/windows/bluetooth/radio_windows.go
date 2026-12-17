//go:build windows

package bluetooth

import (
	"context"
	"errors"
	"sync"

	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// closeDevices releases every device of a graph.
func closeDevices(devices []Device) {
	for _, device := range devices {
		if device != nil {
			_ = device.Close()
		}
	}
}

// errRadioNoResult reports a radio call without a result.
var errRadioNoResult = errors.New("bluetooth: the radio call returned no result")

// Runtime classes used by the radio layer.
const (
	radioClassAdapter    = "Windows.Devices.Bluetooth.BluetoothAdapter"
	radioClassRadio      = "Windows.Devices.Radios.Radio"
	radioClassDeviceInfo = "Windows.Devices.Enumeration.DeviceInformation"
)

// Interface identifiers of the WinRT interfaces used by the radio layer.
var (
	radioIIDAdapterStatics = radioGUID("8b02fb6a-ac4c-4741-8661-8eab7d17ea9f")
	radioIIDAdapter        = radioGUID("7974f04c-5f7a-4a34-9225-a855f84b1a8b")
	radioIIDRadioStatics   = radioGUID("5fb6a12e-67cb-46ae-aae9-65919f86eff4")
	radioIIDRadio          = radioGUID("252118df-b33e-416a-875f-1cf38ae2d83e")
	radioIIDVectorView     = radioGUID("bbe1fa4c-b0e3-4583-baef-1f1b2e483e56")
	radioIIDDeviceInfo     = radioGUID("c17f100e-3a46-4a78-8013-769dc9b97390")
	radioIIDDeviceWatcher  = radioGUID("c9eab97d-8f6b-4f96-a9f4-abc814e22271")
)

// Vtable slots of the WinRT interfaces. The numbers follow the Windows
// metadata order after the three IInspectable methods.
const (
	radioSlotAdapterSelector   = 6
	radioSlotAdapterGetDefault = 8
	radioSlotAdapterLowEnergy  = 9
	radioSlotAdapterPeripheral = 10
	radioSlotAdapterCentral    = 11

	radioSlotGetRadios      = 6
	radioSlotRequestAccess  = 9
	radioSlotSetState       = 6
	radioSlotAddStateChange = 7
	radioSlotRemoveState    = 8
	radioSlotRadioState     = 9
	radioSlotRadioName      = 10
	radioSlotRadioKind      = 11

	radioSlotVectorAt   = 6
	radioSlotVectorSize = 7

	radioSlotCreateWatcher = 14
	radioSlotAddAdded      = 6
	radioSlotRemoveAdded   = 7
	radioSlotAddRemoved    = 10
	radioSlotRemoveRemoved = 11
	radioSlotWatcherStart  = 17
	radioSlotWatcherStop   = 18
)

// WinRT enumeration values read by the radio layer.
const (
	radioKindBluetoothValue int32 = 3
	radioStateOnValue       int32 = 1
	radioStateOffValue      int32 = 2
	radioStateDisabledValue int32 = 3
	radioAccessAllowedValue int32 = 1
	radioAccessDeniedUser   int32 = 2
	radioAccessDeniedSystem int32 = 3
)

// winAdapter is one Bluetooth adapter over a WinRT interface.
type winAdapter struct {
	object winrt.Object
	roles  Roles
}

// Roles returns the roles read when the adapter was activated.
func (a *winAdapter) Roles() Roles { return a.roles }

// Close releases the adapter.
func (a *winAdapter) Close() error { return a.object.Release() }

// winRadio is one system radio over a WinRT interface.
type winRadio struct {
	object winrt.Object
	name   string
	state  RadioState
}

// State returns the state read when the radio was enumerated.
func (r *winRadio) State() RadioState { return r.state }

// Close releases the radio.
func (r *winRadio) Close() error { return r.object.Release() }

// winDevice is one adapter graph read from WinRT.
type winDevice struct {
	adapter Adapter
	radios  []RadioDevice
}

// Adapter returns the default adapter, or nil.
func (d *winDevice) Adapter() Adapter { return d.adapter }

// Radios returns the Bluetooth radios.
func (d *winDevice) Radios() []RadioDevice { return d.radios }

// Close releases the adapter and the radios.
func (d *winDevice) Close() error {
	var first error
	if d.adapter != nil {
		if err := d.adapter.Close(); err != nil && !errors.Is(err, winrt.ErrReleased) {
			first = err
		}
	}
	for _, radio := range d.radios {
		if radio == nil {
			continue
		}
		if err := radio.Close(); err != nil && !errors.Is(err, winrt.ErrReleased) && first == nil {
			first = err
		}
	}
	return first
}

// winSource owns the WinRT runtime, the selected radio subscription and the
// adapter watcher of the radio layer.
type winSource struct {
	mu     sync.Mutex
	rt     *winrt.Runtime
	closed bool
	access Access

	watching    bool
	notify      func()
	radioSub    winrt.Handle
	radioName   string
	watcher     winrt.Object
	watcherSubs []winrt.Handle
}

// winSource implements the platform source.
var _ source = (*winSource)(nil)

// newSource returns the Windows source. The runtime starts on first use.
func newSource(Config) source { return &winSource{} }

// Read returns one plain snapshot. It re-subscribes the selected radio when the
// enumeration moved and keeps every handle inside this file.
func (s *winSource) Read(ctx context.Context) (snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return snapshot{}, errRadioClosed
	}
	rt, err := s.runtimeLocked()
	if err != nil {
		return snapshot{}, mapRadioError(err)
	}
	devices, err := readDevices(ctx, rt)
	if err != nil {
		return snapshot{}, mapRadioError(err)
	}
	snap, selected := snapshotDevices(devices)
	if s.watching {
		if err := s.ensureRadioLocked(s.notify, selected); err != nil {
			closeDevices(devices)
			return snapshot{}, mapRadioError(err)
		}
	}
	closeDevices(devices)
	snap.access = s.access
	return snap, nil
}

// Watch subscribes to the selected radio and the adapter device watcher.
func (s *winSource) Watch(ctx context.Context, notify func()) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errRadioClosed
	}
	if s.watching {
		return s.stop, nil
	}
	rt, err := s.runtimeLocked()
	if err != nil {
		return nil, mapRadioError(err)
	}
	s.notify = notify
	if err := s.startWatcherLocked(rt, notify); err != nil {
		s.releaseWatchLocked()
		return nil, mapRadioError(err)
	}
	devices, err := readDevices(ctx, rt)
	if err != nil {
		s.releaseWatchLocked()
		return nil, mapRadioError(err)
	}
	_, selected := snapshotDevices(devices)
	err = s.ensureRadioLocked(notify, selected)
	closeDevices(devices)
	if err != nil {
		s.releaseWatchLocked()
		return nil, mapRadioError(err)
	}
	s.watching = true
	return s.stop, nil
}

// RequestAccess asks the system for radio access. It runs only when the user
// turns the path on, which is the Start call.
func (s *winSource) RequestAccess(ctx context.Context) (Access, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return AccessUnknown, errRadioClosed
	}
	rt, err := s.runtimeLocked()
	if err != nil {
		return AccessUnknown, mapRadioError(err)
	}
	statics, err := rt.Activate(radioClassRadio, radioIIDRadioStatics)
	if err != nil {
		return AccessUnknown, mapRadioError(err)
	}
	operation, err := radioCallObject(statics, radioSlotRequestAccess, winrt.GUID{})
	radioClose(statics)
	if err != nil {
		return AccessUnknown, mapRadioError(err)
	}
	value, err := radioAwaitInt32(ctx, operation)
	if err != nil {
		return AccessUnknown, mapRadioError(err)
	}
	access := accessValue(value)
	s.access = access
	return access, nil
}

// Close stops the watcher and releases the runtime.
func (s *winSource) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.releaseWatchLocked()
	rt := s.rt
	s.rt = nil
	s.mu.Unlock()
	if rt != nil {
		return rt.Close()
	}
	return nil
}

// stop removes the subscriptions of the source.
func (s *winSource) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releaseWatchLocked()
}

// runtimeLocked returns the runtime, starting it on first use.
func (s *winSource) runtimeLocked() (*winrt.Runtime, error) {
	if s.rt != nil {
		return s.rt, nil
	}
	rt, err := winrt.New()
	if err != nil {
		return nil, err
	}
	s.rt = rt
	return rt, nil
}

// startWatcherLocked registers the adapter add and remove events.
func (s *winSource) startWatcherLocked(rt *winrt.Runtime, notify func()) error {
	adapterStatics, err := rt.Activate(radioClassAdapter, radioIIDAdapterStatics)
	if err != nil {
		return err
	}
	selector := &winrt.StringOut{}
	err = adapterStatics.Call(radioSlotAdapterSelector, selector)
	radioClose(adapterStatics)
	if err != nil {
		return err
	}

	infoStatics, err := rt.Activate(radioClassDeviceInfo, radioIIDDeviceInfo)
	if err != nil {
		return err
	}
	watcher, err := radioCallObject(infoStatics, radioSlotCreateWatcher, radioIIDDeviceWatcher, winrt.StringArg(selector.String()))
	radioClose(infoStatics)
	if err != nil {
		return err
	}
	s.watcher = watcher

	sink := radioSink(notify)
	for _, event := range []winrt.Event{
		{Add: radioSlotAddAdded, Remove: radioSlotRemoveAdded},
		{Add: radioSlotAddRemoved, Remove: radioSlotRemoveRemoved},
	} {
		subscription, err := watcher.Subscribe(event, sink)
		if err != nil {
			return err
		}
		s.watcherSubs = append(s.watcherSubs, subscription)
	}
	return watcher.Call(radioSlotWatcherStart, nil)
}

// ensureRadioLocked subscribes the selected radio when the device changed. The
// name identifies the radio, because enumeration indexes move when a radio is
// plugged in or removed.
func (s *winSource) ensureRadioLocked(notify func(), selected RadioDevice) error {
	if selected == nil {
		if s.radioSub != nil {
			_ = s.radioSub.Release()
			s.radioSub = nil
		}
		s.radioName = ""
		return nil
	}
	radio, ok := selected.(*winRadio)
	if !ok || !radio.object.Valid() {
		if s.radioSub != nil {
			_ = s.radioSub.Release()
			s.radioSub = nil
		}
		s.radioName = ""
		return nil
	}
	if s.radioSub != nil && s.radioName == radio.name {
		return nil
	}
	if s.radioSub != nil {
		_ = s.radioSub.Release()
		s.radioSub = nil
	}
	s.radioName = ""

	subscription, err := radio.object.Subscribe(winrt.Event{
		Add:    radioSlotAddStateChange,
		Remove: radioSlotRemoveState,
	}, radioSink(notify))
	if err != nil {
		return err
	}
	s.radioSub = subscription
	s.radioName = radio.name
	return nil
}

// releaseWatchLocked removes the radio and adapter subscriptions.
func (s *winSource) releaseWatchLocked() {
	s.watching = false
	s.notify = nil
	if s.radioSub != nil {
		_ = s.radioSub.Release()
		s.radioSub = nil
	}
	s.radioName = ""
	for _, subscription := range s.watcherSubs {
		_ = subscription.Release()
	}
	s.watcherSubs = nil
	if s.watcher.Valid() {
		_ = s.watcher.Call(radioSlotWatcherStop, nil)
		_ = s.watcher.Release()
	}
	s.watcher = winrt.Object{}
}

// radioSink returns an event sink that forwards one coalesced notification.
func radioSink(notify func()) winrt.Sink {
	return func(_, _ winrt.Object) {
		if notify != nil {
			notify()
		}
	}
}

// readDevices reads the default adapter and the Bluetooth radios.
func readDevices(ctx context.Context, rt *winrt.Runtime) ([]Device, error) {
	adapter, adapterErr := readDefaultAdapter(ctx, rt)
	radios, radioErr := readRadios(ctx, rt)
	switch {
	case radioErr != nil && adapterErr != nil:
		closeAdapter(adapter)
		closeRadios(radios)
		return nil, radioErr
	case radioErr != nil && errors.Is(radioErr, winrt.ErrAccessDenied):
		closeAdapter(adapter)
		closeRadios(radios)
		return nil, radioErr
	case adapterErr != nil && errors.Is(adapterErr, winrt.ErrAccessDenied):
		closeAdapter(adapter)
		closeRadios(radios)
		return nil, adapterErr
	}
	return []Device{&winDevice{adapter: adapter, radios: radios}}, nil
}

// closeAdapter releases an adapter when it is present.
func closeAdapter(adapter Adapter) {
	if adapter != nil {
		_ = adapter.Close()
	}
}

// closeRadios releases a partially enumerated radio list.
func closeRadios(radios []RadioDevice) {
	for _, radio := range radios {
		if radio != nil {
			_ = radio.Close()
		}
	}
}

// readDefaultAdapter activates the default Bluetooth adapter and reads its
// roles.
func readDefaultAdapter(ctx context.Context, rt *winrt.Runtime) (Adapter, error) {
	statics, err := rt.Activate(radioClassAdapter, radioIIDAdapterStatics)
	if err != nil {
		return nil, err
	}
	operation, err := radioCallObject(statics, radioSlotAdapterGetDefault, radioIIDAdapter)
	radioClose(statics)
	if err != nil {
		return nil, err
	}
	adapter, err := radioAwaitObject(ctx, operation, radioIIDAdapter)
	if err != nil {
		return nil, err
	}
	roles, err := readRoles(adapter)
	if err != nil {
		radioClose(adapter)
		return nil, err
	}
	return &winAdapter{object: adapter, roles: roles}, nil
}

// readRoles reads the low energy, central and peripheral flags.
func readRoles(adapter winrt.Interface) (Roles, error) {
	var roles Roles
	for _, entry := range []struct {
		slot   uint16
		target *bool
	}{
		{radioSlotAdapterLowEnergy, &roles.LowEnergy},
		{radioSlotAdapterCentral, &roles.Central},
		{radioSlotAdapterPeripheral, &roles.Peripheral},
	} {
		value, err := radioBool(adapter, entry.slot)
		if err != nil {
			return Roles{}, err
		}
		*entry.target = value
	}
	return roles, nil
}

// readRadios enumerates the system radios and keeps the Bluetooth ones.
func readRadios(ctx context.Context, rt *winrt.Runtime) ([]RadioDevice, error) {
	statics, err := rt.Activate(radioClassRadio, radioIIDRadioStatics)
	if err != nil {
		return nil, err
	}
	operation, err := radioCallObject(statics, radioSlotGetRadios, radioIIDVectorView)
	radioClose(statics)
	if err != nil {
		return nil, err
	}
	vector, err := radioAwaitObject(ctx, operation, radioIIDVectorView)
	if err != nil {
		return nil, err
	}
	defer radioClose(vector)

	count, err := radioVectorLen(vector)
	if err != nil {
		return nil, err
	}
	radios := make([]RadioDevice, 0, count)
	for index := range count {
		object, err := radioVectorAt(vector, index, radioIIDRadio)
		if err != nil {
			closeRadios(radios)
			return nil, err
		}
		kind, err := radioInt32(object, radioSlotRadioKind)
		if err != nil {
			radioClose(object)
			closeRadios(radios)
			return nil, err
		}
		if kind != radioKindBluetoothValue {
			radioClose(object)
			continue
		}
		state, err := radioInt32(object, radioSlotRadioState)
		if err != nil {
			radioClose(object)
			closeRadios(radios)
			return nil, err
		}
		name, err := radioString(object, radioSlotRadioName)
		if err != nil {
			radioClose(object)
			closeRadios(radios)
			return nil, err
		}
		radios = append(radios, &winRadio{object: object, name: name, state: radioStateValue(state)})
	}
	return radios, nil
}

// radioString reads a string property of one radio interface.
func radioString(object winrt.Interface, slot uint16) (string, error) {
	out := &winrt.StringOut{}
	if err := object.Call(slot, out); err != nil {
		return "", err
	}
	return out.String(), nil
}

// mapRadioError maps a WinRT error to a port or package error.
func mapRadioError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, winrt.ErrClosed):
		return errRadioClosed
	case errors.Is(err, winrt.ErrUnsupported), errors.Is(err, winrt.ErrClassNotFound):
		return ports.ErrBluetoothUnsupported
	case errors.Is(err, winrt.ErrAccessDenied):
		return ports.ErrBluetoothPermission
	default:
		return errRadioWinRT
	}
}

// radioStateValue maps the WinRT enum to the radio state.
func radioStateValue(value int32) RadioState {
	switch value {
	case radioStateOnValue:
		return RadioStateOn
	case radioStateOffValue:
		return RadioStateOff
	case radioStateDisabledValue:
		return RadioStateDisabled
	default:
		return RadioStateUnknown
	}
}

// accessValue maps the WinRT enum to the access state.
func accessValue(value int32) Access {
	switch value {
	case radioAccessAllowedValue:
		return AccessAllowed
	case radioAccessDeniedUser:
		return AccessDeniedByUser
	case radioAccessDeniedSystem:
		return AccessDeniedBySystem
	default:
		return AccessUnknown
	}
}

// radioGUID parses an interface identifier and panics on a malformed literal.
func radioGUID(text string) winrt.GUID {
	guid, err := winrt.ParseGUID(text)
	if err != nil {
		panic(err)
	}
	return guid
}

// radioCallObject invokes a method with an interface result.
func radioCallObject(object winrt.Interface, slot uint16, iid winrt.GUID, args ...winrt.Arg) (winrt.Object, error) {
	out := &winrt.ObjectOut{IID: iid}
	if err := object.Call(slot, out, args...); err != nil {
		return winrt.Object{}, err
	}
	return radioObjectOf(out)
}

// radioObjectOf returns the interface that an out-parameter stored.
func radioObjectOf(out *winrt.ObjectOut) (winrt.Object, error) {
	value := out.Value()
	if value == nil {
		return winrt.Object{}, errRadioNoResult
	}
	object, ok := value.(winrt.Object)
	if !ok {
		return winrt.Object{}, errRadioNoResult
	}
	return object, nil
}

// radioAwaitObject waits for an operation that returns an interface.
func radioAwaitObject(ctx context.Context, operation winrt.Object, iid winrt.GUID) (winrt.Object, error) {
	handle, err := operation.Operation()
	if err != nil {
		return winrt.Object{}, err
	}
	out := &winrt.ObjectOut{IID: iid}
	if err := handle.Await(ctx, out); err != nil {
		return winrt.Object{}, err
	}
	return radioObjectOf(out)
}

// radioAwaitInt32 waits for an operation that returns an enum.
func radioAwaitInt32(ctx context.Context, operation winrt.Object) (int32, error) {
	handle, err := operation.Operation()
	if err != nil {
		return 0, err
	}
	out := &winrt.Int32Out{}
	err = handle.Await(ctx, out)
	return out.Value(), err
}

// radioBool reads a boolean property.
func radioBool(object winrt.Interface, slot uint16) (bool, error) {
	out := &winrt.BoolOut{}
	if err := object.Call(slot, out); err != nil {
		return false, err
	}
	return out.Bool(), nil
}

// radioInt32 reads an enum or a 32-bit property.
func radioInt32(object winrt.Interface, slot uint16) (int32, error) {
	out := &winrt.Int32Out{}
	if err := object.Call(slot, out); err != nil {
		return 0, err
	}
	return out.Value(), nil
}

// radioUint32 reads a 32-bit property.
func radioUint32(object winrt.Interface, slot uint16) (uint32, error) {
	out := &winrt.Uint32Out{}
	if err := object.Call(slot, out); err != nil {
		return 0, err
	}
	return out.Value(), nil
}

// radioVectorLen returns the number of items of a vector view.
func radioVectorLen(vector winrt.Interface) (uint32, error) {
	return radioUint32(vector, radioSlotVectorSize)
}

// radioVectorAt returns one interface item of a vector view.
func radioVectorAt(vector winrt.Interface, index uint32, iid winrt.GUID) (winrt.Object, error) {
	return radioCallObject(vector, radioSlotVectorAt, iid, winrt.Uint32Arg(index))
}

// radioClose releases an interface and ignores a reference that is gone.
func radioClose(object winrt.Interface) {
	if object == nil {
		return
	}
	_ = object.Release()
}
