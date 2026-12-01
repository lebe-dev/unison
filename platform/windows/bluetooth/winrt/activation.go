package winrt

// Factory activates runtime classes. The adapter, the GATT server and the GATT
// client depend on this interface, so their tests can drive a fake without
// Windows.
type Factory interface {
	// Activate returns the interface iid of the activation factory of class.
	Activate(class string, iid GUID) (Interface, error)
	// Instance creates an instance of class and returns its interface iid. A
	// zero iid asks for IInspectable.
	Instance(class string, iid GUID) (Interface, error)
}

// Interface is one referenced interface pointer of a runtime class.
type Interface interface {
	// IID returns the interface identifier.
	IID() GUID
	// QueryInterface returns another interface of the same object.
	QueryInterface(iid GUID) (Interface, error)
	// Call invokes the method at a vtable slot.
	Call(slot uint16, out Out, args ...Arg) error
	// Operation wraps the interface as an asynchronous operation. Await fails
	// when the interface is not an IAsyncOperation or an IAsyncAction.
	Operation() (Operation, error)
	// Subscribe registers an event handler.
	Subscribe(event Event, sink Sink) (Handle, error)
	// Release drops the reference.
	Release() error
}

// Activate returns the activation factory of a runtime class, which carries
// the static methods of the class.
func (r *Runtime) Activate(class string, iid GUID) (Interface, error) {
	if class == "" {
		return nil, ErrEmptyClass
	}
	var result Object
	err := r.Do(func() error {
		ptr, err := activationFactory(class, iid)
		if err != nil {
			return err
		}
		result = r.retain(ptr, iid)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// Instance creates one instance of a runtime class through its default
// constructor. A zero iid asks for IInspectable.
func (r *Runtime) Instance(class string, iid GUID) (Interface, error) {
	if class == "" {
		return nil, ErrEmptyClass
	}
	if iid.IsZero() {
		iid = iidIInspectable
	}
	var result Object
	err := r.Do(func() error {
		ptr, err := activateInstance(class)
		if err != nil {
			return err
		}
		if iid != iidIInspectable {
			queried, err := queryInterface(ptr, iid)
			releaseInterface(ptr)
			if err != nil {
				return err
			}
			ptr = queried
		}
		result = r.retain(ptr, iid)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
