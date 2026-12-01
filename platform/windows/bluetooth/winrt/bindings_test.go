package winrt

import (
	"context"
	"errors"
	"testing"
)

// The fakes below show the shape that the adapter, the GATT server and the
// GATT client use in their tests: they depend on Factory, Interface, Operation
// and Handle, so no Windows host is needed.

// fakeCall records one invocation of a fake interface.
type fakeCall struct {
	slot uint16
	args []Arg
}

// fakeOperation is an Operation that the tests complete directly.
type fakeOperation struct {
	err      error
	released bool
}

// Await returns the result of the fake operation.
func (o *fakeOperation) Await(_ context.Context, _ Out) error { return o.err }

// Release marks the fake operation as released.
func (o *fakeOperation) Release() error {
	o.released = true
	return nil
}

// fakeInterface is one Interface without a platform object.
type fakeInterface struct {
	iid      GUID
	calls    []fakeCall
	text     map[uint16]string
	op       *fakeOperation
	releases int
}

// IID returns the identifier of the fake interface.
func (f *fakeInterface) IID() GUID { return f.iid }

// QueryInterface reports that the fake implements one interface.
func (f *fakeInterface) QueryInterface(GUID) (Interface, error) {
	return nil, ErrNoInterface
}

// Call records the invocation and stores a text result when the test expects
// one.
func (f *fakeInterface) Call(slot uint16, out Out, args ...Arg) error {
	f.calls = append(f.calls, fakeCall{slot: slot, args: args})
	text, ok := f.text[slot]
	if !ok {
		return nil
	}
	textOut, ok := out.(*StringOut)
	if !ok {
		return ErrUnsupported
	}
	value, err := newHString(text)
	if err != nil {
		return err
	}
	textOut.hstr = value
	textOut.store(nil)
	return nil
}

// Operation returns the fake operation of the interface.
func (f *fakeInterface) Operation() (Operation, error) {
	if f.op == nil {
		return nil, ErrUnsupported
	}
	return f.op, nil
}

// Subscribe reports that the fake has no event.
func (f *fakeInterface) Subscribe(Event, Sink) (Handle, error) {
	return nil, ErrUnsupported
}

// Release counts the release of the fake.
func (f *fakeInterface) Release() error {
	f.releases++
	return nil
}

// fakeFactory activates the fake interfaces of the test.
type fakeFactory struct {
	interfaces map[string]Interface
}

// Activate returns the fake interface of a class.
func (f fakeFactory) Activate(class string, iid GUID) (Interface, error) {
	value, ok := f.interfaces[class]
	if !ok {
		return nil, ErrClassNotFound
	}
	if value.IID() != iid {
		return nil, ErrNoInterface
	}
	return value, nil
}

// Instance returns the fake interface of a class.
func (f fakeFactory) Instance(class string, iid GUID) (Interface, error) {
	return f.Activate(class, iid)
}

// readName is the shape of a binding that reads a static text property.
func readName(factory Factory, class string) (string, error) {
	statics, err := factory.Activate(class, iidIInspectable)
	if err != nil {
		return "", err
	}
	defer func() { _ = statics.Release() }()

	var name StringOut
	if err := statics.Call(6, &name, StringArg("local")); err != nil {
		return "", err
	}
	return name.String(), nil
}

// awaitOperation is the shape of a binding that awaits a static operation.
func awaitOperation(ctx context.Context, factory Factory, class string) error {
	statics, err := factory.Activate(class, iidIInspectable)
	if err != nil {
		return err
	}
	defer func() { _ = statics.Release() }()

	op, err := statics.Operation()
	if err != nil {
		return err
	}
	return op.Await(ctx, nil)
}

// TestFakeBindingReadsText covers the binding seam: a GATT style read runs
// against a fake without Windows.
func TestFakeBindingReadsText(t *testing.T) {
	statics := &fakeInterface{iid: iidIInspectable, text: map[uint16]string{6: "Unison"}}
	factory := fakeFactory{interfaces: map[string]Interface{"Fake.GattServer": statics}}

	name, err := readName(factory, "Fake.GattServer")
	if err != nil {
		t.Fatalf("readName: %v", err)
	}
	if name != "Unison" {
		t.Fatalf("name = %q, want Unison", name)
	}
	if len(statics.calls) != 1 || statics.calls[0].slot != 6 {
		t.Fatalf("calls = %+v, want one call on slot 6", statics.calls)
	}
	if len(statics.calls[0].args) != 1 || statics.calls[0].args[0].kind != argString {
		t.Fatalf("args = %+v, want one string", statics.calls[0].args)
	}
	if statics.releases != 1 {
		t.Fatalf("%d releases, want 1", statics.releases)
	}
}

// TestFakeBindingAwaitsOperation covers the asynchronous seam.
func TestFakeBindingAwaitsOperation(t *testing.T) {
	operation := &fakeOperation{}
	statics := &fakeInterface{iid: iidIInspectable, op: operation}
	factory := fakeFactory{interfaces: map[string]Interface{"Fake.GattClient": statics}}

	if err := awaitOperation(context.Background(), factory, "Fake.GattClient"); err != nil {
		t.Fatalf("awaitOperation: %v", err)
	}
	if statics.releases != 1 {
		t.Fatalf("%d releases, want 1", statics.releases)
	}
}

// TestFakeFactoryErrors covers the errors of the seam.
func TestFakeFactoryErrors(t *testing.T) {
	factory := fakeFactory{interfaces: map[string]Interface{}}
	if _, err := factory.Activate("Fake.Missing", iidIInspectable); !errors.Is(err, ErrClassNotFound) {
		t.Fatalf("Activate error = %v, want ErrClassNotFound", err)
	}
}
