//go:build !btspike

// Package bluetooth implements the macOS CoreBluetooth backend of the
// Bluetooth bearer.
//
// The port lifecycle is provided by the shared platform backend; this package
// maps the CoreBluetooth bridge objects to it.
//
// One process owns one central manager and one peripheral manager on a single
// serial dispatch queue. The managers publish and scan the project GATT service,
// and every open link carries the main and the pairing logical channels of the
// bearer. The Objective-C bridge keeps all CoreBluetooth state and its bounded
// queues behind synchronous calls from Go, so no CoreBluetooth callback ever
// runs Go code, and nothing of a closed session is delivered after Close.
//
// The radio session is optional for the daemon: an unsupported host, a denied
// permission or a switched-off adapter is reported through the port state and
// never fails the process.
package bluetooth
