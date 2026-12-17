// Package platformbluetooth provides the platform-independent Bluetooth radio
// lifecycle behind ports.Bluetooth.
//
// A platform adapter supplies the radio through Platform, Session and Link. The
// backend owns the session, the discovery bursts, the link adoption, the
// counters and the teardown, so every operating system gets the same behavior:
// one session at a time, bounded scans, deduplicated candidates, exactly one
// main and one pairing channel per link, and no callback delivered after its
// session or link ended.
//
// The backend only recognizes ErrTimeout, which a Session returns from
// NextCandidate and Accept when its wait expires without an event. Every other
// error is passed through to the caller unchanged, so an adapter keeps the
// mapping from its native status codes to ports and core errors.
package platformbluetooth
