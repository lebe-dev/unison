package bte2e

import (
	"bytes"
	"fmt"
	"os"
	"sync"
	"testing"

	"lukechampine.com/blake3"

	"github.com/lebe-dev/unison/core/clip"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/node"
)

// mimeTextPlain is the clipboard text type of the scenarios.
const mimeTextPlain = clip.MIMETextPlain

// e2eFault is a defect that the checks of a scenario have to reject. It is
// selected with the BT_E2E_INJECT environment variable so the negative runs
// prove that a passing scenario is not vacuous.
type e2eFault int

const (
	// faultNone runs the scenario as it is.
	faultNone e2eFault = iota
	// faultDuplicateEvent repeats every peer-online event, as a node that
	// reported one migration twice would.
	faultDuplicateEvent
	// faultCorruptPayload flips one byte of every fetched payload.
	faultCorruptPayload
)

// String returns the value of BT_E2E_INJECT that selects the fault.
func (f e2eFault) String() string {
	switch f {
	case faultDuplicateEvent:
		return "duplicate"
	case faultCorruptPayload:
		return "corrupt"
	default:
		return "none"
	}
}

// injectedFault reads the fault of the run.
func injectedFault(t *testing.T) e2eFault {
	t.Helper()

	switch os.Getenv("BT_E2E_INJECT") {
	case "", "none":
		return faultNone
	case faultDuplicateEvent.String():
		return faultDuplicateEvent
	case faultCorruptPayload.String():
		return faultCorruptPayload
	default:
		t.Fatalf("unknown BT_E2E_INJECT value %q, want duplicate or corrupt", os.Getenv("BT_E2E_INJECT"))
		return faultNone
	}
}

// corrupt returns the payload with the fault applied, if it is a payload fault.
func (f e2eFault) corrupt(data []byte) []byte {
	if f != faultCorruptPayload || len(data) == 0 {
		return data
	}
	data[len(data)-1] ^= 0xff
	return data
}

// eventLog records the events of one device, so a scenario can count the
// online events of a migration.
type eventLog struct {
	mu     sync.Mutex
	events []node.Event
	fault  e2eFault
	done   chan struct{}
}

// recordEvents subscribes to the device and records its events until the test
// ends. The fault of the run is applied to the recorded stream.
func recordEvents(t *testing.T, d *device) *eventLog {
	t.Helper()
	return recordWithFault(t, d, injectedFault(t))
}

// recordWithFault records the events of the device and injects the fault into
// the stream, so the negative test drives the same path as a real run.
func recordWithFault(t *testing.T, d *device, fault e2eFault) *eventLog {
	t.Helper()

	sub := d.Subscribe()
	log := &eventLog{fault: fault, done: make(chan struct{})}
	go func() {
		defer close(log.done)
		for event := range sub.Events() {
			log.append(event)
		}
	}()
	t.Cleanup(func() {
		sub.Close()
		<-log.done
	})
	return log
}

// append stores one event and repeats a peer-online event when the run injects
// a duplicate.
func (l *eventLog) append(event node.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.fault == faultDuplicateEvent && event.Kind == node.EventPeerOnline {
		l.events = append(l.events, event)
	}
	l.events = append(l.events, event)
}

// reset forgets the events recorded so far.
func (l *eventLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = nil
}

// checkOneOnline returns an error unless the log holds exactly one peer-online
// event about the peer and it reports the path. A short settle follows the wait
// for a path, so a late duplicate is caught as well.
func (l *eventLog) checkOneOnline(peer model.DeviceID, path model.Path) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	var paths []model.Path
	for _, event := range l.events {
		if event.Kind == node.EventPeerOnline && event.Peer == peer {
			paths = append(paths, event.Path)
		}
	}
	if len(paths) != 1 || paths[0] != path {
		return fmt.Errorf("want exactly one peer-online event for %s on %s, got %v", peer, path, paths)
	}
	return nil
}

// checkPayload returns an error unless the fetched payload equals the source
// and hashes to the recorded hash.
func checkPayload(want, got []byte, hash [32]byte) error {
	if !bytes.Equal(want, got) {
		return fmt.Errorf("payload differs from the source: %d bytes, want %d", len(got), len(want))
	}
	if sum := blake3.Sum256(got); sum != hash {
		return fmt.Errorf("payload hash is %x, want %x", sum, hash)
	}
	return nil
}

// TestChecksRejectInjectedFaults proves that the checks of the scenarios fail
// on a duplicated event and on a corrupt payload. It needs no node, so it runs
// in milliseconds.
func TestChecksRejectInjectedFaults(t *testing.T) {
	peer := model.DeviceID{1}
	online := node.Event{Kind: node.EventPeerOnline, Peer: peer, Path: model.PathBluetooth}

	clean := &eventLog{fault: faultNone, done: make(chan struct{})}
	clean.append(online)
	if err := clean.checkOneOnline(peer, model.PathBluetooth); err != nil {
		t.Fatalf("one online event was rejected: %v", err)
	}

	duplicated := &eventLog{fault: faultNone, done: make(chan struct{})}
	duplicated.append(online)
	duplicated.append(online)
	if err := duplicated.checkOneOnline(peer, model.PathBluetooth); err == nil {
		t.Fatal("two online events passed the duplicate check")
	}

	injected := &eventLog{fault: faultDuplicateEvent, done: make(chan struct{})}
	injected.append(online)
	if err := injected.checkOneOnline(peer, model.PathBluetooth); err == nil {
		t.Fatal("the duplicated event of the injection passed the check")
	}

	want := []byte("payload of the end-to-end scenario")
	hash := blake3.Sum256(want)
	if err := checkPayload(want, bytes.Clone(want), hash); err != nil {
		t.Fatalf("the intact payload was rejected: %v", err)
	}
	corrupt := faultCorruptPayload.corrupt(bytes.Clone(want))
	if err := checkPayload(want, corrupt, hash); err == nil {
		t.Fatal("a corrupt payload passed the payload check")
	}

	if faultCorruptPayload.corrupt(make([]byte, 0)) == nil {
		t.Fatal("an empty payload was lost")
	}
}
