//nolint:gosec // The out-parameters are passed to the WinRT ABI.
package winrt

import "unsafe"

// argKind is the ABI type of one argument.
type argKind uint8

// ABI types of the arguments the bindings pass.
const (
	argString argKind = iota + 1
	argBool
	argUint32
	argUint16
	argInt32
	argGUID
	argObject
	argUint64
)

// Arg is one in-argument of a WinRT method call.
type Arg struct {
	kind argKind
	text string
	num  uint64
	guid GUID
	obj  Object
}

// StringArg passes a WinRT string. The runtime creates and drops the string
// around the call.
func StringArg(text string) Arg { return Arg{kind: argString, text: text} }

// BoolArg passes a WinRT boolean.
func BoolArg(value bool) Arg {
	var num uint64
	if value {
		num = 1
	}
	return Arg{kind: argBool, num: num}
}

// Uint32Arg passes an unsigned 32-bit value.
func Uint32Arg(value uint32) Arg { return Arg{kind: argUint32, num: uint64(value)} }

// Uint16Arg passes an unsigned 16-bit value.
func Uint16Arg(value uint16) Arg { return Arg{kind: argUint16, num: uint64(value)} }

// Uint64Arg passes an unsigned 64-bit value, such as a Bluetooth address.
func Uint64Arg(value uint64) Arg { return Arg{kind: argUint64, num: value} }

// Int32Arg passes a signed 32-bit value.
func Int32Arg(value int32) Arg { return Arg{kind: argInt32, num: uint64(int64(value))} }

// GUIDArg passes an interface identifier.
func GUIDArg(value GUID) Arg { return Arg{kind: argGUID, guid: value} }

// ObjectArg passes an interface that stays alive for the duration of the call.
func ObjectArg(value Object) Arg { return Arg{kind: argObject, obj: value} }

// Out receives the trailing out-parameter of a WinRT method. The nil interface
// stands for a method without one.
type Out interface {
	// slot is the memory the callee writes the value into.
	slot() unsafe.Pointer
	// store reads the value after a successful call.
	store(rt *Runtime)
	// discard drops a value that a failed call may have written.
	discard()
}

// StringOut receives a WinRT string.
type StringOut struct {
	hstr HString
	text string
	set  bool
}

func (o *StringOut) slot() unsafe.Pointer { return o.hstr.slot() }

func (o *StringOut) store(_ *Runtime) {
	o.text = o.hstr.String()
	o.hstr.Close()
	o.set = true
}

func (o *StringOut) discard() { o.hstr.Close() }

// String returns the received text.
func (o *StringOut) String() string { return o.text }

// Set reports whether the call stored a string.
func (o *StringOut) Set() bool { return o.set }

// BoolOut receives a WinRT boolean.
type BoolOut struct {
	value uint8
	set   bool
}

func (o *BoolOut) slot() unsafe.Pointer { return unsafe.Pointer(&o.value) }

func (o *BoolOut) store(_ *Runtime) {
	o.set = true
}

func (o *BoolOut) discard() { o.value = 0 }

// Bool returns the received value.
func (o *BoolOut) Bool() bool { return o.value != 0 }

// Set reports whether the call stored a value.
func (o *BoolOut) Set() bool { return o.set }

// Uint32Out receives an unsigned 32-bit value.
type Uint32Out struct {
	value uint32
	set   bool
}

func (o *Uint32Out) slot() unsafe.Pointer { return unsafe.Pointer(&o.value) }

func (o *Uint32Out) store(_ *Runtime) {
	o.set = true
}

func (o *Uint32Out) discard() { o.value = 0 }

// Value returns the received value.
func (o *Uint32Out) Value() uint32 { return o.value }

// Set reports whether the call stored a value.
func (o *Uint32Out) Set() bool { return o.set }

// Uint16Out receives an unsigned 16-bit value, such as the maximum PDU size of
// a session.
type Uint16Out struct {
	value uint16
	set   bool
}

func (o *Uint16Out) slot() unsafe.Pointer { return unsafe.Pointer(&o.value) }

func (o *Uint16Out) store(_ *Runtime) {
	o.set = true
}

func (o *Uint16Out) discard() { o.value = 0 }

// Value returns the received value.
func (o *Uint16Out) Value() uint16 { return o.value }

// Set reports whether the call stored a value.
func (o *Uint16Out) Set() bool { return o.set }

// Uint64Out receives an unsigned 64-bit value, such as a Bluetooth address.
type Uint64Out struct {
	value uint64
	set   bool
}

func (o *Uint64Out) slot() unsafe.Pointer { return unsafe.Pointer(&o.value) }

func (o *Uint64Out) store(_ *Runtime) {
	o.set = true
}

func (o *Uint64Out) discard() { o.value = 0 }

// Value returns the received value.
func (o *Uint64Out) Value() uint64 { return o.value }

// Set reports whether the call stored a value.
func (o *Uint64Out) Set() bool { return o.set }

// Int32Out receives a signed 32-bit value.
type Int32Out struct {
	value int32
	set   bool
}

func (o *Int32Out) slot() unsafe.Pointer { return unsafe.Pointer(&o.value) }

func (o *Int32Out) store(_ *Runtime) {
	o.set = true
}

func (o *Int32Out) discard() { o.value = 0 }

// Value returns the received value.
func (o *Int32Out) Value() int32 { return o.value }

// Set reports whether the call stored a value.
func (o *Int32Out) Set() bool { return o.set }

// GUIDOut receives an interface identifier.
type GUIDOut struct {
	value GUID
	set   bool
}

func (o *GUIDOut) slot() unsafe.Pointer { return unsafe.Pointer(&o.value) }

func (o *GUIDOut) store(_ *Runtime) {
	o.set = true
}

func (o *GUIDOut) discard() { o.value = GUID{} }

// Value returns the received identifier.
func (o *GUIDOut) Value() GUID { return o.value }

// Set reports whether the call stored a value.
func (o *GUIDOut) Set() bool { return o.set }

// ObjectOut receives an interface reference. The receiver becomes an owned
// reference of the runtime, so the caller releases it.
type ObjectOut struct {
	// IID is the interface the method returns.
	IID GUID

	value uintptr
	obj   Object
	set   bool
}

func (o *ObjectOut) slot() unsafe.Pointer { return unsafe.Pointer(&o.value) }

func (o *ObjectOut) store(rt *Runtime) {
	ptr := o.value
	o.value = 0
	if ptr == 0 {
		return
	}
	o.obj = rt.retain(ptr, o.IID)
	o.set = true
}

func (o *ObjectOut) discard() {
	if o.value != 0 {
		releaseInterface(o.value)
		o.value = 0
	}
}

// Value returns the received interface, or nil when the call stored none.
func (o *ObjectOut) Value() Interface {
	if !o.set {
		return nil
	}
	return o.obj
}

// Set reports whether the call stored an interface.
func (o *ObjectOut) Set() bool { return o.set }
