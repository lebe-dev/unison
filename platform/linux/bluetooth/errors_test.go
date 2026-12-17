//go:build !windows

package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// TestCentralFailureMapping checks every BlueZ error name and the redaction of
// the daemon message.
func TestCentralFailureMapping(t *testing.T) {
	const secret = "/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF"
	cases := []struct {
		name     string
		err      error
		want     error
		wantNone bool
	}{
		{name: "nil", err: nil, wantNone: true},
		{name: "already connected", err: dbus.NewError("org.bluez.Error.AlreadyConnected", []any{secret}), wantNone: true},
		{name: "does not exist", err: dbus.NewError("org.bluez.Error.DoesNotExist", []any{secret}), want: platformbluetooth.ErrCandidate},
		{name: "unknown object", err: dbus.NewError("org.freedesktop.DBus.Error.UnknownObject", []any{secret}), want: platformbluetooth.ErrCandidate},
		{name: "unknown method", err: dbus.NewError("org.freedesktop.DBus.Error.UnknownMethod", []any{secret}), want: platformbluetooth.ErrCandidate},
		{name: "unknown interface", err: dbus.NewError("org.freedesktop.DBus.Error.UnknownInterface", []any{secret}), want: platformbluetooth.ErrCandidate},
		{name: "unknown property", err: dbus.NewError("org.freedesktop.DBus.Error.UnknownProperty", []any{secret}), want: platformbluetooth.ErrCandidate},
		{name: "service unknown", err: dbus.NewError("org.freedesktop.DBus.Error.ServiceUnknown", []any{secret}), want: platformbluetooth.ErrCandidate},
		{name: "name has no owner", err: dbus.NewError("org.freedesktop.DBus.Error.NameHasNoOwner", []any{secret}), want: platformbluetooth.ErrCandidate},
		{name: "in progress", err: dbus.NewError("org.bluez.Error.InProgress", []any{secret}), want: ports.ErrBluetoothBusy},
		{name: "not ready", err: dbus.NewError("org.bluez.Error.NotReady", []any{secret}), want: ports.ErrBluetoothOff},
		{name: "not authorized", err: dbus.NewError("org.bluez.Error.NotAuthorized", []any{secret}), want: ports.ErrBluetoothPermission},
		{name: "not permitted", err: dbus.NewError("org.bluez.Error.NotPermitted", []any{secret}), want: ports.ErrBluetoothPermission},
		{name: "access denied", err: dbus.NewError("org.freedesktop.DBus.Error.AccessDenied", []any{secret}), want: ports.ErrBluetoothPermission},
		{name: "auth failed", err: dbus.NewError("org.freedesktop.DBus.Error.AuthFailed", []any{secret}), want: ports.ErrBluetoothPermission},
		{name: "failed", err: dbus.NewError("org.bluez.Error.Failed", []any{secret}), want: corebt.ErrLinkLost},
		{name: "value error", err: dbus.Error{Name: "org.bluez.Error.DoesNotExist", Body: []any{secret}}, want: platformbluetooth.ErrCandidate},
		{name: "wrapped", err: fmt.Errorf("bus: %w", error(dbus.NewError("org.bluez.Error.InProgress", []any{secret}))), want: ports.ErrBluetoothBusy},
		{name: "context canceled", err: context.Canceled, want: context.Canceled},
		{name: "context deadline", err: context.DeadlineExceeded, want: context.DeadlineExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := centralFailure(tc.err)
			if tc.wantNone {
				if got != nil {
					t.Fatalf("centralFailure = %v, want nil", got)
				}
				return
			}
			if !errors.Is(got, tc.want) {
				t.Fatalf("centralFailure = %v, want %v", got, tc.want)
			}
			if strings.Contains(got.Error(), secret) {
				t.Fatalf("centralFailure kept the daemon message: %v", got)
			}
		})
	}
}

// TestLinkFailureMapping checks the error mapping of the data plane.
func TestLinkFailureMapping(t *testing.T) {
	if got := linkFailure(nil); got != nil {
		t.Fatalf("linkFailure(nil) = %v", got)
	}
	if got := linkFailure(fmt.Errorf("wrap: %w", context.Canceled)); !errors.Is(got, context.Canceled) {
		t.Fatalf("canceled link failure = %v", got)
	}
	if got := linkFailure(dbus.NewError("org.bluez.Error.DoesNotExist", nil)); !errors.Is(got, platformbluetooth.ErrCandidate) {
		t.Fatalf("missing object link failure = %v", got)
	}
	if got := linkFailure(dbus.NewError("org.bluez.Error.Failed", nil)); !errors.Is(got, corebt.ErrLinkLost) {
		t.Fatalf("generic link failure = %v", got)
	}

	if got := acquiredFailure(nil); got != nil {
		t.Fatalf("acquiredFailure(nil) = %v", got)
	}
	if got := acquiredFailure(io.EOF); !errors.Is(got, corebt.ErrLinkLost) {
		t.Fatalf("acquired EOF = %v", got)
	}
	if got := acquiredFailure(fmt.Errorf("wrap: %w", net.ErrClosed)); !errors.Is(got, corebt.ErrClosed) {
		t.Fatalf("acquired closed = %v", got)
	}
	if got := acquiredFailure(errors.New("broken pipe")); !errors.Is(got, corebt.ErrLinkLost) {
		t.Fatalf("acquired failure = %v", got)
	}

	if got := peripheralFailure(ErrPeripheralClosed); !errors.Is(got, corebt.ErrClosed) {
		t.Fatalf("closed peripheral = %v", got)
	}
	if got := peripheralFailure(ErrPeripheralTimeout); !errors.Is(got, corebt.ErrLinkLost) {
		t.Fatalf("peripheral failure = %v", got)
	}

	sendCases := []struct {
		err  error
		want error
	}{
		{ErrPeripheralQueueFull, corebt.ErrQueueFull},
		{fmt.Errorf("wrap: %w", ErrPeripheralClosed), corebt.ErrClosed},
		{ErrPeripheralValue, corebt.ErrFragmentTooLarge},
		{ErrPeripheralTimeout, corebt.ErrLinkLost},
	}
	for _, tc := range sendCases {
		if got := sendFailure(tc.err); !errors.Is(got, tc.want) {
			t.Fatalf("sendFailure(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

// TestPeripheralDBusErrorRedaction keeps only the name of a D-Bus error.
func TestPeripheralDBusErrorRedaction(t *testing.T) {
	const secret = "/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF"
	err := peripheralDBusError(dbus.NewError(peripheralErrNotAuthorized, []any{secret}))
	if err == nil || !strings.Contains(err.Error(), peripheralErrNotAuthorized) {
		t.Fatalf("peripheralDBusError = %v, want the error name", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("peripheralDBusError kept the message: %v", err)
	}
	plain := errors.New("local failure")
	if got := peripheralDBusError(plain); !errors.Is(got, plain) {
		t.Fatalf("peripheralDBusError of a local error = %v", got)
	}
}

// TestIsTransient checks which connect failures keep a candidate cached.
func TestIsTransient(t *testing.T) {
	for _, err := range []error{
		ports.ErrBluetoothBusy,
		fmt.Errorf("wrap: %w", platformbluetooth.ErrTimeout),
		context.Canceled,
		context.DeadlineExceeded,
	} {
		if !isTransient(err) {
			t.Fatalf("%v is not transient", err)
		}
	}
	for _, err := range []error{platformbluetooth.ErrCandidate, corebt.ErrLinkLost, ports.ErrBluetoothPermission} {
		if isTransient(err) {
			t.Fatalf("%v is transient", err)
		}
	}
}

// TestVariantHelpers checks the D-Bus value conversion helpers.
func TestVariantHelpers(t *testing.T) {
	one := dbus.ObjectPath("/one")
	two := dbus.ObjectPath("/two")
	if got := variantPaths(dbus.MakeVariant([]dbus.ObjectPath{one, two})); len(got) != 2 || got[0] != one || got[1] != two {
		t.Fatalf("variantPaths of object paths = %v", got)
	}
	mixed := variantPaths(dbus.MakeVariant([]any{one, "not a path", two}))
	if len(mixed) != 2 || mixed[0] != one || mixed[1] != two {
		t.Fatalf("variantPaths of a mixed list = %v", mixed)
	}
	if got := variantPaths(dbus.MakeVariant("not a list")); got != nil {
		t.Fatalf("variantPaths of a string = %v", got)
	}
	if got := variantString(dbus.MakeVariant("text")); got != "text" {
		t.Fatalf("variantString = %q", got)
	}
	if got := variantString(dbus.MakeVariant(1)); got != "" {
		t.Fatalf("variantString of a number = %q", got)
	}
	if got := variantPath(dbus.MakeVariant(one)); got != one {
		t.Fatalf("variantPath = %q", got)
	}
	if got := variantPath(dbus.MakeVariant("text")); got != "" {
		t.Fatalf("variantPath of a string = %q", got)
	}
}

// TestDiscoveryFailureMapping checks the error of a failed discovery session.
func TestDiscoveryFailureMapping(t *testing.T) {
	if got := discoveryFailure(platformbluetooth.ErrCandidate); !errors.Is(got, ports.ErrBluetoothUnsupported) {
		t.Fatalf("discoveryFailure of a missing candidate = %v", got)
	}
	busy := ports.ErrBluetoothBusy
	if got := discoveryFailure(busy); !errors.Is(got, busy) {
		t.Fatalf("discoveryFailure of a busy radio = %v", got)
	}
	if err := callAdapter(context.Background(), nil, "", "method"); !errors.Is(err, ports.ErrBluetoothUnsupported) {
		t.Fatalf("callAdapter without a bus = %v", err)
	}
}
