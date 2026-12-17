# Bluetooth

[Русский](bluetooth.ru.md) | English

Bluetooth is a third packet bearer next to the local network and the relay. It carries the same QUIC
connection, transport authentication and session as the other bearers, and it carries clipboard text
only. The radio is optional and off until the user turns it on: a missing radio, a denied permission
or a backend that cannot start never stops the local network or the relay.

## Availability

| Platform | Backend | State |
|----------|---------|-------|
| Android | `app.unison.bluetooth` over the gomobile bridge | available |
| macOS | `platform/darwin/bluetooth` over CoreBluetooth | available |
| Windows | none in this release | not available |
| Linux | `platform/linux/bluetooth` over BlueZ | available |

On Windows the daemon supplies no radio, so `BluetoothState.supported` is false, the desktop app
shows "Not available" and `unison status` prints `bluetooth not supported`. The three settings keys
still travel in the settings file, so a document from a device with Bluetooth applies on one
without it.

Android runs the core in the app process, so the backend lives in the app and follows the foreground
service. The three Nearby devices permissions `BLUETOOTH_SCAN`, `BLUETOOTH_ADVERTISE` and
`BLUETOOTH_CONNECT` are requested on Android 12 and newer; before Android 12 the install time
Bluetooth permissions and `ACCESS_FINE_LOCATION` are used, because scanning requires the location
permission there. The scan declares `neverForLocation` on Android 12 and newer. Bluetooth Low Energy
is an optional feature of the manifest, so the app installs on a device without it and the path
stays off.

On macOS the backend uses CoreBluetooth through cgo and has to run from a signed app bundle. A daemon
built without cgo reports the backend as unsupported.

## Stack

```
session streams
    |
core/transport            QUIC, TLS 1.3, certificates, auth proof
    |
net.PacketConn
    |
core/bluetooth            datagrams and fragments, main and pairing channels
    |
platform bearer           Android gomobile bridge, CoreBluetooth or BlueZ
```

One physical GATT link carries two logical packet channels. The `main` channel serves the trusted
session and the `pairing` channel serves a pairing listener, so the pairing ALPN, verifier and
policy never merge with the trusted listener. Each channel is its own `net.PacketConn`; the node owns
the physical link and closes it when its session ends.

## GATT service

The service and the characteristics use one project owned 128-bit UUID prefix:

| Object | UUID | Operation | Purpose |
|--------|------|-----------|---------|
| service | `7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a01` | - | the bearer |
| metadata | `7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a02` | read, indicate | version, flags, discovery tags, pairing locator |
| uplink | `7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a03` | write without response | fragments from the central |
| downlink | `7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a04` | notify | fragments to the central |
| control | `7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a05` | write, indicate | the negotiated ATT payload |

The standard descriptor `00002902-0000-1000-8000-00805f9b34fb` subscribes the downlink and the
control notifications.

Advertising publishes only the service UUID, in the main advertisement and not in a scan response
alone. It carries no device name, no transmit power, no device ID, no role and no certificate. A
device learns the flags, the tags and the locator only after it connects and reads the metadata.

### Metadata v1

```
version:u8              1
flags:u8                main 0x01, pairing 0x02, friends 0x04
main_tag_count:u8
main_tags:[8]byte[]
friend_tag_count:u8
friend_tags:[8]byte[]
pairing_locator:[8]byte?  only with the pairing flag
```

| Limit | Value |
|-------|-------|
| Metadata record | 256 bytes |
| Main discovery tags | 3 |
| Friend discovery tags | 16 |
| Tag and locator | 8 bytes |

The flags and the fields have to agree: the main flag requires a main tag, the friends flag requires
a friend tag and the pairing flag requires a locator, and the reverse holds as well. Unknown flag
bits are preserved and ignored inside version 1; another major version, a trailing byte or an
over-limit count is refused. A tag is a truncated discovery HMAC of the ten minute epoch, and the
locator is random per pairing window. Neither is an identity and neither is persisted.

## Fragments

Every fragment starts with an 11-byte header. All multi-byte numbers are big endian.

| Field | Size | Meaning |
|-------|------|---------|
| `version` | 1 byte | `1` |
| `channel` | 1 byte | `1` main, `2` pairing |
| `packet_id` | 4 bytes | the datagram the fragment belongs to |
| `packet_len` | 2 bytes | the datagram length, in the first fragment only |
| `fragment_no` | 2 bytes | the position in the datagram |
| `flags` | 1 byte | first `0x01`, last `0x02`, reset `0x04` |

| Limit | Value |
|-------|-------|
| Datagram | 1452 bytes, the largest QUIC packet |
| ATT payload | 20 to 512 bytes |
| Fragments in flight per link | 2 |
| Incomplete datagrams per channel | 8 |
| Reassembly payload per link | 64 KiB |
| Reassembly timeout | 10 s |

The central derives the ATT payload from the platform and clamps it to 20 to 512 bytes: Android
requests an MTU of 515 and subtracts the 3-byte ATT header, CoreBluetooth reads the maximum write
length without a response. The central writes the payload to the control characteristic as the
`0x04` MTU report, a message type byte and a 16-bit value, before it sends the first fragment. A
peripheral that never receives a report serves the link at 20 bytes. The central writes without a
response and the peripheral notifies; two fragments may be in flight in each direction, and the
confirmation of the platform releases the credit. A full window blocks the write instead of growing
a queue.

The reassembler keeps at most 8 incomplete datagrams, 64 KiB of their payload and 10 s per datagram;
it drops the oldest datagram to make room, because the sender retransmits it. A duplicate fragment is
ignored, a missing fragment loses only its datagram, and an inconsistent length or order is a
protocol error that closes the link. Each channel queues at most 64 complete datagrams; a full queue
stops the read loop and backpressures the peer.

Unison does not use the system Bluetooth pairing or bonding. Trust comes from the transport
certificate and the pairing confirmation, so a Bluetooth link is encrypted and authenticated by
QUIC and TLS above the bearer, not by the operating system.

## Path selection

| Content | Order |
|---------|-------|
| clipboard text | local network, Bluetooth, relay |
| image, history blob, file | local network, relay |

A path of higher rank replaces one of lower rank, but Bluetooth never replaces a live local network
session. Bluetooth replaces the relay for text, and the relay replaces Bluetooth when an item of
another kind needs a bearer. There is exactly one winning session per paired device.

`bluetooth.prefer_text` (default true) controls the choice between Bluetooth and the relay for text.
When it is off, text stays on the relay whenever no local network is available and no Bluetooth
search starts. Text above `policy.bluetooth.max_size` (64 KiB by default) is recorded in the history
and not applied on this path. Images, history blobs and files never use Bluetooth: a blob is never
fetched over it, and an explicit file offer that has only the Bluetooth path fails with
`FailedPrecondition` and a message that the path carries text only.

Bluetooth discovery is event driven. A text item that has no local network path starts one burst of
5 s when the radio runs and text prefers Bluetooth; concurrent items share the running burst. Each
candidate is dialed at most once per peer and burst, and no scan runs outside a burst. The first
text of a session that already exists on the relay is still delivered there, because path selection
does not delay ordinary clipboard synchronization; the burst then moves the session for the
following items.

Candidates live in memory only, at most 32 entries with a 10 minute lifetime. The advertised
metadata is refreshed every 5 minutes and after a pairing window opens or closes. A stopped radio
session checks the adapter and the permission every 2 s. A failed Bluetooth attempt backs off on its
own counters and never marks the peer unreachable on the local network.

## Settings and local API

| Setting | Default | Meaning |
|---------|---------|---------|
| `bluetooth.enabled` | `false` | the path may run |
| `bluetooth.prefer_text` | `true` | text prefers Bluetooth to the relay |
| `policy.bluetooth.max_size` | `65536` | the largest text item applied over Bluetooth |

The settings file carries the same values as `bluetooth_enabled`, `bluetooth_prefer_text` and
`bluetooth_max_size_bytes`; see [Settings file](settings-file.md).

`GetStatusResponse.bluetooth` and the `EVENT_KIND_BLUETOOTH` event carry one `BluetoothState`:

| Field | Meaning |
|-------|---------|
| `supported` | the platform has a backend |
| `enabled` | the stored switch, not the running session |
| `prefer_text` | the stored preference of text over the relay |
| `permission` | `UNSPECIFIED`, `GRANTED` or `DENIED` |
| `adapter` | `UNSPECIFIED`, `OFF` or `ON` |
| `detail` | a short explanation of a backend that cannot start |

A device with the switch on and the adapter off therefore reports `enabled = true` and
`adapter = OFF`. A platform without a backend reports `supported = false` and leaves the permission
and the adapter `UNSPECIFIED`. A backend that cannot start keeps `supported = true` and fills
`detail`, so a missing service or a failed start is a state and not a daemon failure.

The port errors map to connect codes:

| Cause | Code |
|-------|------|
| no backend or unsupported hardware | `Unimplemented` |
| denied permission | `PermissionDenied` |
| adapter off | `FailedPrecondition` |
| backend busy, retryable | `Unavailable` |
| image or files over Bluetooth | `FailedPrecondition` |
| transient timeout | `DeadlineExceeded` |

The command line reads the same state:

```sh
unison status
unison settings bluetooth
unison settings bluetooth on|off
unison settings bluetooth prefer-text on|off
unison settings bluetooth limit <size>
unison policy
```

`unison status` prints the Bluetooth state in its own line and the path in the device state, for
example `on, adapter off` or `on, text over relay`. `unison settings bluetooth limit` accepts a size
such as `64k`, and `unison policy` prints the Bluetooth limit next to the network policy.

## Pairing

A pairing window listens on the local network and on Bluetooth at the same time. The window binds the
UDP listener and asks the node for the pairing channel of every incoming Bluetooth link, so one
physical link serves both the pairing exchange and a trusted session without sharing a listener. A
window that cannot bind UDP still opens on Bluetooth alone. While `bluetooth.enabled` is off the
window attaches no Bluetooth bearer, so opening a window or scanning a Bluetooth code starts no scan,
advertisement or connection.

The short code flow is shared by the bearers. The same six digits and four emoji, the same exchange
and the same limits apply, so a Bluetooth pairing is not weaker than a local network pairing. The
window accepts 4 new connections per 10 s and 8 pending exchanges across every bearer together, and
the node holds at most 8 incoming Bluetooth links for the window while it decides which one carries
the pairing exchange.

The QR code of version 2 carries an optional `bt` parameter, the 8-byte locator of the showing
window, next to the addresses. A code with a locator always uses version 2 and a code can have
addresses, a locator or both. The scanning device runs the addresses and a Bluetooth search for the
locator in parallel: the search lasts 5 s, connects to at most 4 matching devices and skips any
device that fails the pinned certificate check. The first route that completes the pinned TLS
handshake wins, the other route is cancelled, and the confirmation flow is unchanged.

The locator is regenerated for every window, lives only while the window is open (3 minutes by
default, extendable) and is removed from the metadata when the window closes or expires. It is not
logged, persisted, put into an event or exposed by the local API.

## Backends

### Android

`app.unison.bluetooth` implements the `ports.Bluetooth` contract in the app process and decodes every
gomobile bridge message on one Bluetooth thread. The peripheral publishes the service UUID in a
connectable legacy advertisement, negotiates the MTU and applies the `0x04` report. The central
scans by service UUID, reads the metadata of a candidate, requests the ATT MTU, subscribes the
downlink and writes the report before it sends a fragment. The advertisement restarts 300 ms after a
disconnect, and the permission state is read at service start, on adapter broadcasts and on the
refresh action of the app.

`UnisonService` is the foreground service of the type `connectedDevice` and owns the core. The
backend is created before `Mobile.start`, reports its state right after it and is released with the
service, so the radio never outlives the core. The service keeps running in the operating modes of
the app, and a reboot starts the service without opening a scanner or an advertiser while the
setting is off.

### macOS

`platform/darwin/bluetooth` implements the port over CoreBluetooth. One process has one backend and
one radio session, made of a `CBCentralManager` and a `CBPeripheralManager` on a single serial
dispatch queue. Every CoreBluetooth call runs on that queue, and Go reaches it with a synchronous
dispatch, while a delegate callback runs inline without calling into Go. Framework callbacks only
fill bounded queues that Go drains, so a late callback after `Stop` is ignored and cannot reach a
closed link. Hardware identifiers stay in the bridge and map to the in-process labels `peer-N`. A
second radio session in one process is refused as busy.

The daemon is built with cgo and stays inside the signed app bundle at `Contents/MacOS/unisond`,
because the Bluetooth permission belongs to the bundle identity. `NSBluetoothAlwaysUsageDescription`
is required in `Info.plist` of the app and of the development daemon, and the packaging and
verification scripts check the key, the daemon placement and the signature. The system Bluetooth prompt
appears only after the user turns the switch on: while the path is off the daemon reads a static
capability and creates no CoreBluetooth manager. A sandboxed build needs the
`com.apple.security.device.bluetooth` entitlement; the shipped bundle is not sandboxed and needs
none. A daemon built without cgo reports unsupported.

macOS has no API for a peripheral to disconnect a central. Closing a peripheral side link releases
the session state and drops the queued fragments, but the physical connection stays until the central
disconnects or goes idle.

### Linux

`platform/linux/bluetooth` implements the port over BlueZ on the system D-Bus. The radio needs
`bluetoothd` and an adapter that provides `Adapter1`, `GattManager1` and `LEAdvertisingManager1`. The
layer never powers the adapter and never asks BlueZ to pair or bond, so an adapter that is off stays
off and the state reports `adapter = OFF`. Denied system bus access is reported as
`permission = DENIED` and never stops the daemon.

The state layer subscribes to the owner, object manager and property signals of `org.bluez`, so a
started service, a plugged adapter or a power change reaches the daemon without polling. While the
path is off, the state and the capability read the bus without a subscription and change nothing.

A session registers the local GATT application and, when the setting enables it, the advertisement.
Discovery runs only inside a burst: it filters on the service UUID and the LE transport, probes a
peer with a short connection to read its metadata, and closes the probe connection again. Candidate
identities are process local labels such as `peer-1`; bus paths, adapter addresses and device aliases
never reach the log or the port. When BlueZ provides `AcquireWrite` or `AcquireNotify`, the bearer
uses the acquired descriptor, otherwise it falls back to `WriteValue` and `StartNotify`.

The physical connection belongs to BlueZ: closing a peripheral link releases the session state but
does not force the connection to close.

### Windows

There is no Bluetooth backend on Windows in this release. The daemon passes no radio, so the path
stays off, no advertisement and no scan run, and the local network and the relay are unchanged. The
desktop app shows "Not available" in Settings > Network, and `unison status` prints `bluetooth not
supported`.

## Interface

Android has an opt-in on the first run screen, off by default, and a Bluetooth page under Settings
after Network and the relay. The page holds the master switch, the prefer text switch, a live state
line and the recovery action of the current state:

| State | Card | Action |
|-------|------|--------|
| no backend or no BLE hardware | the path is not supported | none |
| switch off | the path is not used | none |
| permission denied | Bluetooth waits for its permission | `Allow access`, or `Open app settings` after a permanent denial |
| adapter off | the system Bluetooth is off | `Open Bluetooth settings` |
| backend failure | the `detail` of the daemon | none, a later event replaces it |
| ready | nearby devices are reachable | none |

The page ends with the text-only sentence. The path label "Bluetooth" appears on the devices screen,
in the history row of the origin device and in the share screen. The switches mirror the core and
are read back after every write; nothing turns Bluetooth on for an existing install.

On the desktop the section is in Settings > Network, after the paired devices and before the relay.
It has the same two switches, the state and the text-only sentence:

| State | Text |
|-------|------|
| no backend | Not available |
| permission denied | Permission needed |
| adapter off | Bluetooth is off |
| `detail` set | Not working |
| switch on | On |
| switch off | Off |

The devices screen shows the Bluetooth path next to the local network and the relay, a connection
row while the device is online and the text-only note while its path is Bluetooth. A transfer row
shows the current path of the peer, because a transfer carries no path of its own. The sidebar
repeats a blocked state while the switch is on and the path cannot run.

## Observability

`bluetooth.Counters` is one bounded snapshot with a fixed set of keys: scan bursts started,
finished and failed, scan candidates, metadata probes started, succeeded and rate limited, sessions
started and stopped, links opened and closed by reason, dials started and failed, ATT payload
buckets, fragments and datagrams sent, received, dropped and timed out, reconnects, migrations for
text, image and files, text bytes and a throughput bucket. The ATT payload buckets are 20, 21 to 64,
65 to 128, 129 to 182, 183 to 244 and 245 to 512 bytes. The throughput buckets are below 1 KiB/s, 1
to 4, 4 to 16, 16 to 32, 32 to 64 and at or above 64 KiB/s.

The node merges its own counters with the counters of a backend that implements
`bluetooth.Reporter`, and `Node.BluetoothMetrics()` returns the merged snapshot. Every field is an
aggregate, so the set of keys never depends on the number of peers or devices. The local API reports
the state and not the counters.

A link and a radio session end with one close reason: none, local, peer, superseded, timeout,
link_lost, session_ended, context, queue_full, frame_error, failed or unknown. The same tokens are
used by every backend, so a diagnostic export reads the same reason on Android and on the desktop.

At debug level a state change writes one line with fixed fields: a discovery burst start and end, a
session attach, start and stop, a link open and close with its ATT payload bucket and reason, a text
throughput bucket, and the counters when a session stops. Logs, the application log and diagnostics
never carry a MAC address, an operating system UUID, a platform handle, a discovery tag, a pairing
locator, a certificate fingerprint or a payload. The journal and the export replace them with a
placeholder of their shape, and a Bluetooth address is a short link label, because
`bluetooth.NewAddr` turns a MAC-shaped label into a digest. `BluetoothState.detail` holds only a
short backend reason, which the interface renders verbatim.

## Troubleshooting

| Symptom | Cause | Action |
|---------|-------|--------|
| "Not available" or `bluetooth not supported` | this system has no backend in this release, or the build has no cgo on macOS | use the local network or the relay |
| the switch is disabled on Android | the device has no Bluetooth Low Energy hardware | use the local network or the relay |
| permission denied | the system refused the Bluetooth permission, or it was reset | allow the permission in the app settings of the system and return to the app |
| adapter off | Bluetooth is switched off in the system settings | turn Bluetooth on; on Android the button opens the system page |
| "Not working" with a detail | the backend cannot start, for example a missing service | read the detail in `unison status`, check the adapter and the permission, and turn the switch off and on |
| devices do not find each other over Bluetooth | no local network, both switches on, but no search runs | copy a text item, which starts the 5 s search; Bluetooth discovery is never continuous |
| the link drops after a system update or a pairing attempt elsewhere | a stale system bond for the device | forget the device on both sides in the system Bluetooth settings and let Unison connect again; Unison does not use system bonding |
| a text item does not arrive over Bluetooth | it is above `policy.bluetooth.max_size` | raise the limit, or let the item use the local network or the relay |
| an image or a file does not use Bluetooth | Bluetooth never carries images, history blobs or files | use the local network or the relay |
| the macOS prompt does not appear, or Bluetooth stays blocked | the daemon runs outside the signed bundle, or the permission was already refused | start the bundle, check System Settings > Privacy & Security > Bluetooth, and turn the switch on |

## Limits

| Limit | Value |
|-------|-------|
| Metadata record | 256 bytes |
| Datagram | 1452 bytes |
| ATT payload | 20 to 512 bytes |
| Fragment header | 11 bytes |
| Fragments in flight per link | 2 |
| Incomplete datagrams per channel | 8 |
| Reassembly payload per link | 64 KiB |
| Reassembly timeout | 10 s |
| Complete datagrams queued per channel | 64 |
| Discovery burst | 5 s |
| Remembered candidates | 32 for 10 minutes |
| Pairing window | 3 minutes, extendable |
| Pairing connections | 4 per 10 s, 8 pending |
| QR locator search | 5 s, at most 4 devices |
