package node

import (
	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/model"
)

// BluetoothMetrics returns the aggregate Bluetooth counters of the node and of
// its radio backend. The snapshot carries no peer, handle or hardware label.
func (n *Node) BluetoothMetrics() bluetooth.Counters {
	counters := n.btMetrics.Snapshot()
	if reporter, ok := n.bt.(bluetooth.Reporter); ok {
		counters = counters.Add(reporter.Counters())
	}
	return counters
}

// logBluetoothMetrics writes the counters at a state change. The line carries a
// fixed set of attributes and never runs in a loop.
func (n *Node) logBluetoothMetrics(message string, attrs ...any) {
	counters := n.BluetoothMetrics().LogAttrs()
	fields := make([]any, 0, len(attrs)+len(counters))
	fields = append(fields, attrs...)
	fields = append(fields, counters...)
	n.log.Debug(message, fields...)
}

// bluetoothKind maps a content kind to the counter kind.
func bluetoothKind(kind model.Kind) bluetooth.DataKind {
	switch kind {
	case model.KindText:
		return bluetooth.KindText
	case model.KindImage:
		return bluetooth.KindImage
	case model.KindFiles:
		return bluetooth.KindFiles
	default:
		return bluetooth.KindUnspecified
	}
}

// textBytes returns the payload size of a text item without its content.
func textBytes(item model.ClipItem) uint64 {
	if item.Kind != model.KindText {
		return 0
	}
	var total uint64
	for _, representation := range item.Representations {
		if representation.Size > 0 {
			total += representation.Size
			continue
		}
		total += uint64(len(representation.Inline))
	}
	return total
}

// bluetoothBurstEnded counts the end of a burst and logs the path state.
func (n *Node) bluetoothBurstEnded(burst *bluetoothBurst) {
	n.btMetrics.ScanBurstFinished()
	n.logBluetoothMetrics("bluetooth discovery burst ended", "tried", len(burst.tried))
}

// bluetoothSessionStarted records a started radio session.
func (n *Node) bluetoothSessionStarted() {
	n.btMetrics.SessionStarted()
	n.logBluetoothMetrics("bluetooth radio session started")
}

// bluetoothSessionStopped records a stopped radio session.
func (n *Node) bluetoothSessionStopped(reason bluetooth.CloseReason) {
	n.btMetrics.SessionStopped()
	n.logBluetoothMetrics("bluetooth radio session stopped", "reason", reason.String())
}

// bluetoothLinkOpened logs an opened physical link and its ATT payload.
func (n *Node) bluetoothLinkOpened(mtu int, incoming bool) {
	n.logBluetoothMetrics("bluetooth link opened",
		"mtu", bluetooth.MTUBucket(mtu), "incoming", incoming)
}

// bluetoothLinkClosed logs a closed physical link with its reason. A session
// that ends without an error was closed by the peer.
func (n *Node) bluetoothLinkClosed(err error) {
	reason := bluetooth.CloseReasonOf(err)
	if reason == bluetooth.CloseNone {
		reason = bluetooth.ClosePeer
	}
	n.logBluetoothMetrics("bluetooth link closed", "reason", reason.String())
}

// noteBluetoothText records text bytes that a Bluetooth session carried.
func (l *link) noteBluetoothText(bytes uint64) {
	if bytes == 0 {
		return
	}
	l.mu.Lock()
	if l.online && l.path == model.PathBluetooth {
		l.btTextBytes += bytes
	}
	l.mu.Unlock()
}
