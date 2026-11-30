package api

import (
	"testing"

	"connectrpc.com/connect"

	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/policy"
	"github.com/lebe-dev/unison/core/ports"
)

// TestCodeOfBluetooth checks that a Bluetooth failure keeps the reason a client
// shows as an actionable message.
func TestCodeOfBluetooth(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want connect.Code
	}{
		{"unsupported", ports.ErrBluetoothUnsupported, connect.CodeUnimplemented},
		{"permission", ports.ErrBluetoothPermission, connect.CodePermissionDenied},
		{"adapter off", ports.ErrBluetoothOff, connect.CodeFailedPrecondition},
		{"busy", ports.ErrBluetoothBusy, connect.CodeUnavailable},
		{"kind", policy.BluetoothRefusal(model.KindFiles), connect.CodeFailedPrecondition},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := codeOf(test.err); got != test.want {
				t.Fatalf("code is %s, want %s", got, test.want)
			}
		})
	}
}
