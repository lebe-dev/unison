package main

import (
	"github.com/lebe-dev/unison/core/protocol"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
)

// The protocol notices go through info, so with --json they land on stderr and
// stdout keeps carrying only JSON.

// writeDaemonProtocolNotice warns when the daemon speaks another protocol than
// this client.
func (a *app) writeDaemonProtocolNotice(status *localv1.GetStatusResponse) {
	version := status.GetProtocolVersion()
	if version == 0 {
		return
	}
	switch protocol.Compare(version) {
	case protocol.PeerNewer:
		a.info("this client speaks protocol %d, the daemon speaks protocol %d: update this client",
			protocol.Version, version)
	case protocol.PeerOlder:
		a.info("this client speaks protocol %d, the daemon speaks protocol %d: update the daemon",
			protocol.Version, version)
	}
}

// writeDeviceProtocolNotices warns about every device that speaks another
// protocol than this client.
func (a *app) writeDeviceProtocolNotices(devices []*localv1.Device) {
	for _, device := range devices {
		switch {
		case device.GetProtocolNewer():
			a.info("device %s speaks a newer protocol (%d); update this client",
				deviceLabel(device.GetDeviceId(), device.GetName()), device.GetProtocolVersion())
		case device.GetProtocolOlder():
			a.info("device %s speaks an older protocol (%d); update that device",
				deviceLabel(device.GetDeviceId(), device.GetName()), device.GetProtocolVersion())
		}
	}
}

// writeRelayProtocolNotice warns when the relay speaks another protocol than
// this client.
func (a *app) writeRelayProtocolNotice(relay *localv1.Relay) {
	switch {
	case relay.GetProtocolNewer():
		a.info("the relay speaks a newer protocol (%d); update this client", relay.GetProtocolVersion())
	case relay.GetProtocolOlder():
		a.info("the relay speaks an older protocol (%d); update the relay", relay.GetProtocolVersion())
	}
}
