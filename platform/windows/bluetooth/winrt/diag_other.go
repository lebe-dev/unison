//go:build !windows

package winrt

// InspectProbe is one interface that a diagnostic queries from a factory.
type InspectProbe struct {
	// Name labels the interface in the report.
	Name string
	// IID is the interface identifier to query.
	IID GUID
}

// InspectRequest describes one activation diagnostic.
type InspectRequest struct {
	// Class is the runtime class name to activate.
	Class string
	// Statics is the interface requested from RoGetActivationFactory.
	Statics GUID
	// Probes are queried from the factory in order.
	Probes []InspectProbe
	// Method is a vtable slot of Statics. A zero slot skips the call.
	Method uint16
	// MethodName labels the method call in the report.
	MethodName string
	// ResultProbes are queried from the interface that the method returned.
	ResultProbes []InspectProbe
	// Control is one further method that the diagnostic calls.
	Control *InspectMethod
}

// InspectMethod is one method that a diagnostic calls without arguments.
type InspectMethod struct {
	// Name labels the call in the report.
	Name string
	// Slot is the vtable slot of the interface.
	Slot uint16
	// Text reports a method that returns a WinRT string.
	Text bool
}

// Apartment reports that the platform has no apartment.
func (r *Runtime) Apartment() (string, HResult) { return "none", 0 }

// Inspect reports that the platform has no WinRT runtime.
func (r *Runtime) Inspect(InspectRequest) []string {
	return []string{"apartment none, RoInitialize skipped", "verdict first failure: RoInitialize hr=0x80004005"}
}
