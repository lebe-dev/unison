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
	if got := Uint64Arg(0xAABBCCDDEEFF).num; got != 0xAABBCCDDEEFF {
		t.Fatalf("Uint64Arg = %#x", got)
	}
	guid := GUID{Data1: 1}
	if GUIDArg(guid).guid != guid {
		t.Fatal("GUIDArg lost the identifier")
	}
	if arg := ObjectArg(Object{}); arg.kind != argObject || arg.obj.ref != nil {
		t.Fatalf("ObjectArg = %+v", arg)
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
	flag.value = 1
	small.value = 517
	medium.value = 0xFFFFFFFF
	signed.value = -1
	id.value = GUID{Data1: 7}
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
	if !flag.Bool() || small.Value() != 517 || medium.Value() != 0xFFFFFFFF || signed.Value() != -1 || id.Value().Data1 != 7 {
		t.Fatal("a stored out-parameter lost the value the callee wrote")
	}
	for _, out := range outs {
		out.discard()
	}
	if flag.Bool() || small.Value() != 0 || medium.Value() != 0 || signed.Value() != 0 || !id.Value().IsZero() {
		t.Fatal("discard did not clear a value left by a failed call")
	}
}

// TestObjectOutRetainsTheInterface covers the owned reference of an object
// out-parameter.
func TestObjectOutRetainsTheInterface(t *testing.T) {
	rt := newTestRuntime()
	out := &ObjectOut{IID: GUID{Data1: 0xABCD}}
	if out.Set() || out.Value() != nil {
		t.Fatal("an empty out-parameter reports an interface")
	}

	// A null result is not an error: the method simply returned none.
	out.store(rt)
	if out.Set() || len(rt.objects) != 0 {
		t.Fatal("a null interface was stored")
	}

	out.value = 0x1000
	out.store(rt)
	if !out.Set() || out.Value() == nil {
		t.Fatal("the returned interface was not stored")
	}
	if got := out.Value().IID(); got.Data1 != 0xABCD {
		t.Fatalf("stored interface iid = %v", got)
	}
	if out.value != 0 {
		t.Fatalf("out-parameter still holds the raw pointer %#x", out.value)
	}
	if len(rt.objects) != 1 {
		t.Fatalf("%d references tracked, want 1", len(rt.objects))
	}
}
