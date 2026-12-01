//go:build !windows

package winrt

import "fmt"

// Emit receives one diagnostic line.
type Emit func(line string)

// InspectProbe is one interface that a diagnostic queries from a factory.
type InspectProbe struct {
	// Name labels the interface in the report.
	Name string
	// IID is the interface identifier to query.
	IID GUID
}

// InspectMethod is one method that a diagnostic calls without in-arguments.
type InspectMethod struct {
	// Name labels the call in the report.
	Name string
	// Slot is the vtable slot of the interface.
	Slot uint16
	// Text reports a method that returns a WinRT string.
	Text bool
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
	// ProbeCompletion tests the completion handler path.
	ProbeCompletion bool
}

// ProbeCompletionResult holds the raw results of one completion probe.
type ProbeCompletionResult struct {
	// Put is the result of putting a handler.
	Put HResult
	// Get is the result of reading the handler property.
	Get HResult
	// GetHandler is the handler pointer that the property reported.
	GetHandler uintptr
	// Remove is the result of putting a null handler.
	Remove HResult
	// Delivered reports that the handler ran before it was removed.
	Delivered bool
}

// ProbeCompletion reports that the platform has no operation to probe.
func (r *Runtime) ProbeCompletion(uintptr) ProbeCompletionResult {
	return ProbeCompletionResult{Put: HResultFail}
}

// Apartment reports that the platform has no apartment.
func (r *Runtime) Apartment() (string, HResult) { return "none", 0 }

// Inspect reports that the platform has no WinRT runtime.
func (r *Runtime) Inspect(req InspectRequest, emit Emit) string {
	if emit == nil {
		return "RoInitialize hr=0x80004005"
	}
	emit(fmt.Sprintf("apartment none, class %s", req.Class))
	verdict := "RoInitialize hr=0x80004005"
	emit("verdict first failure: " + verdict)
	return verdict
}
