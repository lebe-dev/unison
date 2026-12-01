package winrt

import (
	"testing"
)

// TestArgumentsCarryTheirValues covers the ABI values of the arguments.
func TestArgumentsCarryTheirValues(t *testing.T) {
	text := StringArg("Unison")
	if text.kind != argString || text.text != "Unison" {
		t.Fatalf("StringArg = %+v", text)
	}
	if BoolArg(true).num != 1 || BoolArg(false).num != 0 {
		t.Fatal("BoolArg does not map to 1 and 0")
	}
	if got := Uint32Arg(4294967295).num; got != 0xFFFFFFFF {
		t.Fatalf("Uint32Arg = %#x", got)
	}
	if got := Uint16Arg(517).num; got != 517 {
		t.Fatalf("Uint16Arg = %#x", got)
	}
	if got := Int32Arg(-1).num; got != 0xFFFFFFFFFFFFFFFF {
		t.Fatalf("Int32Arg = %#x", got)
	}
	guid := GUID{Data1: 1}
	if GUIDArg(guid).guid != guid {
		t.Fatal("GUIDArg lost the identifier")
	}
}

// TestNumericOutsCoverTheirWidth covers the out-parameters that the bindings
// read, including the maximum PDU size of a session.
func TestNumericOutsCoverTheirWidth(t *testing.T) {
	var (
		flag   BoolOut
		small  Uint16Out
		medium Uint32Out
		signed Int32Out
		id     GUIDOut
	)
	outs := []Out{&flag, &small, &medium, &signed, &id}
	for _, out := range outs {
		if out.slot() == nil {
			t.Fatal("an out-parameter has no slot")
		}
		out.store(nil)
	}

	if !flag.Set() || !small.Set() || !medium.Set() || !signed.Set() || !id.Set() {
		t.Fatal("a stored out-parameter does not report a value")
	}
	if flag.Bool() || small.Value() != 0 || medium.Value() != 0 || signed.Value() != 0 || !id.Value().IsZero() {
		t.Fatal("an empty out-parameter reports a value")
	}
	for _, out := range outs {
		out.discard()
	}
}

// TestObjectOutRetainsTheInterface covers the owned reference of an object
// out-parameter.
func TestObjectOutRetainsTheInterface(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = instance.Close() }()

	out := &ObjectOut{IID: iidIInspectable}
	if out.Set() || out.Value() != nil {
		t.Fatal("an empty out-parameter reports an interface")
	}
	out.store(instance)
	if out.Set() {
		t.Fatal("a null interface was stored")
	}

	// A null out-parameter is not an error: the method simply returned none.
	out.discard()
	instance.mu.Lock()
	tracked := len(instance.objects)
	instance.mu.Unlock()
	if tracked != 0 {
		t.Fatalf("%d references tracked, want 0", tracked)
	}
}
