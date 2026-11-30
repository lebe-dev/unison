package mobile

import (
	"fmt"
	"testing"

	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/node"
	"github.com/lebe-dev/unison/core/pairing"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/protocol"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
)

// TestEventKindToProto checks that every node event keeps its kind on the way
// to the host, which selects the notification by it.
func TestEventKindToProto(t *testing.T) {
	cases := map[node.EventKind]localv1.EventKind{
		node.EventPeerOnline:       localv1.EventKind_EVENT_KIND_PEER_ONLINE,
		node.EventPeerUnreachable:  localv1.EventKind_EVENT_KIND_PEER_UNREACHABLE,
		node.EventPeerOffline:      localv1.EventKind_EVENT_KIND_PEER_OFFLINE,
		node.EventClipboard:        localv1.EventKind_EVENT_KIND_CLIPBOARD,
		node.EventClipDownload:     localv1.EventKind_EVENT_KIND_CLIP_DOWNLOAD,
		node.EventClipApply:        localv1.EventKind_EVENT_KIND_CLIP_APPLY,
		node.EventTransfer:         localv1.EventKind_EVENT_KIND_TRANSFER,
		node.EventPeerIncompatible: localv1.EventKind_EVENT_KIND_PEER_INCOMPATIBLE,
		node.EventPairingCandidate: localv1.EventKind_EVENT_KIND_PAIRING_CANDIDATE,
		node.EventPairingRequest:   localv1.EventKind_EVENT_KIND_PAIRING_REQUEST,
		node.EventPairingPaired:    localv1.EventKind_EVENT_KIND_PAIRING_PAIRED,
		node.EventPairingFailed:    localv1.EventKind_EVENT_KIND_PAIRING_FAILED,
		node.EventPairingClosed:    localv1.EventKind_EVENT_KIND_PAIRING_CLOSED,
		node.EventBluetoothState:   localv1.EventKind_EVENT_KIND_BLUETOOTH,
	}
	for kind, want := range cases {
		if got := eventKindToProto(kind); got != want {
			t.Errorf("eventKindToProto(%v) = %v, want %v", kind, got, want)
		}
	}
}

// TestPathToProto checks that every path keeps its local API value on the way
// to the host.
func TestPathToProto(t *testing.T) {
	cases := map[model.Path]localv1.Path{
		model.PathUnknown:   localv1.Path_PATH_UNSPECIFIED,
		model.PathLAN:       localv1.Path_PATH_LAN,
		model.PathRelay:     localv1.Path_PATH_RELAY,
		model.PathBluetooth: localv1.Path_PATH_BLUETOOTH,
	}
	for path, want := range cases {
		if got := pathToProto(path); got != want {
			t.Errorf("path %s: got %s, want %s", path, got, want)
		}
	}
}

// TestContentToPayloadCarriesTheItemID checks that the host learns which item
// it writes, so a keyboard can tell the write from a copy of the user.
func TestContentToPayloadCarriesTheItemID(t *testing.T) {
	content := ports.Content{
		ItemID:          "0f8fad5b-d9cb-469f-a165-70867728950e",
		Screenshot:      true,
		Representations: []ports.Representation{{MIME: "text/plain", Data: []byte("hello")}},
	}

	payload := contentToPayload(content)

	if got := payload.GetItemId(); got != content.ItemID {
		t.Fatalf("payload names item %q, want %q", got, content.ItemID)
	}
	if !payload.GetScreenshot() {
		t.Fatal("payload omitted the screenshot flag")
	}
	converted, err := contentFromPayload(payload)
	if err != nil {
		t.Fatalf("convert payload: %v", err)
	}
	if !converted.Screenshot {
		t.Fatal("converted content omitted the screenshot flag")
	}
}

// TestLocalEventFailureReason checks that the host gets the reason of an
// unreachable device next to the technical error.
func TestLocalEventFailureReason(t *testing.T) {
	event := localEventToProto(node.Event{
		Kind: node.EventPairingFailed,
		Err:  fmt.Errorf("%w: 192.168.1.2:4000: timeout", pairing.ErrUnreachable),
	})
	if event.GetFailureReason() != localv1.FailureReason_FAILURE_REASON_UNREACHABLE || event.GetError() == "" {
		t.Errorf("event = %v, want an unreachable failure with details", event)
	}
	if got := localEventToProto(node.Event{
		Kind:          node.EventPairingFailed,
		Version:       protocol.Version - 1,
		ProtocolOlder: true,
		Err:           pairing.ErrIncompatibleVersion,
	}); got.GetFailureReason() != localv1.FailureReason_FAILURE_REASON_INCOMPATIBLE_PROTOCOL || !got.GetProtocolOlder() {
		t.Errorf("incompatible pairing = %v, want incompatible older", got)
	}
	if got := localEventToProto(node.Event{Kind: node.EventPairingFailed, Err: pairing.ErrRejected}); got.GetFailureReason() != localv1.FailureReason_FAILURE_REASON_UNSPECIFIED {
		t.Errorf("reason of a refusal = %v, want none", got.GetFailureReason())
	}
}

// TestLocalEventProtocolVersion checks that the host learns which side has to
// be updated.
func TestLocalEventProtocolVersion(t *testing.T) {
	event := localEventToProto(node.Event{
		Kind:          node.EventPeerIncompatible,
		Version:       protocol.Version + 1,
		ProtocolNewer: true,
	})
	if event.GetProtocolVersion() != protocol.Version+1 || !event.GetProtocolNewer() {
		t.Fatalf("event = %v, want a newer peer", event)
	}
}

// TestLocalEventBluetooth checks that the Bluetooth state keeps its fields on
// the way to the host.
func TestLocalEventBluetooth(t *testing.T) {
	event := localEventToProto(node.Event{
		Kind: node.EventBluetoothState,
		Bluetooth: &node.BluetoothStatus{
			Supported:  true,
			Enabled:    true,
			PreferText: false,
			Permission: ports.PermissionDenied,
			Adapter:    ports.AdapterOff,
			Detail:     "the adapter is off",
		},
	})
	if event.GetKind() != localv1.EventKind_EVENT_KIND_BLUETOOTH {
		t.Fatalf("kind is %s", event.GetKind())
	}
	state := event.GetBluetooth()
	if !state.GetSupported() || !state.GetEnabled() || state.GetPreferText() {
		t.Errorf("state is %v", state)
	}
	if state.GetPermission() != localv1.BluetoothPermission_BLUETOOTH_PERMISSION_DENIED {
		t.Errorf("permission is %s", state.GetPermission())
	}
	if state.GetAdapter() != localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_OFF {
		t.Errorf("adapter is %s", state.GetAdapter())
	}
	if state.GetDetail() != "the adapter is off" {
		t.Errorf("detail is %q", state.GetDetail())
	}
}

func TestPlatformToProto(t *testing.T) {
	tests := map[string]struct {
		platform model.Platform
		want     localv1.Platform
	}{
		"macos":   {platform: model.PlatformMacOS, want: localv1.Platform_PLATFORM_MACOS},
		"windows": {platform: model.PlatformWindows, want: localv1.Platform_PLATFORM_WINDOWS},
		"android": {platform: model.PlatformAndroid, want: localv1.Platform_PLATFORM_ANDROID},
		"linux":   {platform: model.PlatformLinux, want: localv1.Platform_PLATFORM_LINUX},
		"unknown": {platform: model.PlatformUnknown, want: localv1.Platform_PLATFORM_UNSPECIFIED},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := platformToProto(test.platform); got != test.want {
				t.Fatalf("platformToProto = %v, want %v", got, test.want)
			}
		})
	}
}
