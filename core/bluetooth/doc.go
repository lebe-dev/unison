//go:build !btspike

// Package bluetooth defines the BLE wire formats that carry QUIC datagrams
// between two Unison nodes, and the packet connections built on them: the GATT
// service identifiers, the bounded metadata record, the fragment encoding with
// its reassembler, and the link that multiplexes the main and pairing channels
// of one physical connection.
//
// Security model:
//   - BLE is only a packet bearer. Authentication, encryption and integrity
//     come from the transport stack above it, never from the link or from
//     metadata.
//   - Advertising exposes only the service UUID. Discovery tags and the
//     pairing locator are rotating values inside a bounded metadata record and
//     are not identities.
//   - Every decoder rejects unknown major versions, over-limit values and
//     encodings that are not canonical, and checks its limits before it
//     allocates from a length read from the wire.
//   - The package does not log tags, locators or payload bytes.
//   - The codecs own no OS resources. A Link owns one platform bearer and the
//     goroutines of its read loop.
package bluetooth
