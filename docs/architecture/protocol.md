# Protocol

[Русский](protocol.ru.md) | English

Two devices speak three layers below the clipboard and the files: QUIC, the transport authentication
and the session. Everything above them is a protobuf message defined in `proto/unison/wire/v1`.

```
clip, history, blob, share        domain handlers
session                            control stream, request and transfer streams
transport                          QUIC, TLS 1.3, certificates, auth proof
QUIC / UDP (+ relay datagrams, + BLE fragments)
```

## Protocol version

One version covers the peer protocol and the relay protocol. `core/protocol` holds it and the current
value is `1`. Raise it when a change is not backwards compatible.

Every client checks the version it receives:

| Client | Check |
|--------|-------|
| daemon and mobile core | `Hello` of a peer, `PairRequest` and `PairResponse` during pairing |
| relay client | `RegisterResult` of the relay |
| relay server | `Register` of a client |

A peer with the same version continues. A peer with another version is reported on both sides: when
the peer is newer, this client needs an update; when it is older, the peer needs an update. Both
sides log a warning and the daemon reports both directions through the local API, so the command
line, the desktop app and the Android app show it; the relay server and client log a warning in both
directions as well.

## Transport

`core/transport` runs peer connections over QUIC. Both sides present the self-signed certificate of
their device identity; the certificate carries the Ed25519 and ML-DSA-65 public keys and the device
ID derived from them.

| Property | Value |
|----------|-------|
| TLS | 1.3, mutual certificates, no session tickets |
| Key exchange | X25519MLKEM768 only, no classical fallback |
| ALPN, peers | `unison/1` |
| ALPN, pairing | `unison-pair/1` |
| Keepalive | 25 s |
| Idle timeout | 60 s |
| Handshake timeout | 10 s |
| Incoming streams | 32 bidirectional, 128 unidirectional |
| Packet size | 1200 to 1452 bytes |

Both certificates are self-signed and carry the device ID as their common name. The client does not
verify a CA chain: `PeerVerifier` makes the trust decision, twice. It runs during the handshake to
refuse an unknown or revoked device, and after it to collect the identity and the role; both calls
have to accept, and an implementation fails closed. A connection whose handshake did not use the
hybrid key exchange is closed with `CodeInsecure` (`0x02`).

The first stream of a peer connection carries the authentication proof. Both sides sign
`EKM(32) || role(1) || device_id(32)` with the ML-DSA-65 key, where the EKM comes from the TLS
exporter label `unison/1 auth`. The frame is fixed at 3343 bytes, so it binds the identity key to
the exporter secret, the role and the device ID and a recorded session cannot be replayed into
another connection. Each side checks the role of the peer against its own trust record. A proof that
does not verify closes the connection with `CodeAuthFailed` (`0x01`).

The pairing listener is a separate listener with the pairing ALPN. It accepts unknown certificates
and leaves the decision to a `PairingPolicy`: `AcceptPairingPeer` for the short code flow, or
`PinCertificate(fingerprint)` for the QR flow. The listener exists only while a window is open.

## Bluetooth bearer

Bluetooth is a third packet bearer below the same QUIC stack. `core/bluetooth` turns its datagrams
into fragments and back and exposes each logical channel as a `net.PacketConn`; the platform backend
carries the fragments over BLE GATT. One physical link carries two channels, `main` for the trusted
session and `pairing` for a pairing listener, so the pairing ALPN and verifier stay separate. The
bearer is optional: a missing radio, a denied permission or a failed backend leaves the local
network and the relay unchanged.

The bearer is text only. It is available on Android and macOS; Windows and Linux have no backend in
this release and report the path as unsupported. Text prefers the local network, then Bluetooth, then
the relay, and Bluetooth never replaces a live local network session. Images, history blobs and files
never use it: their order is the local network, then the relay.

The service UUID `7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a01` is the only content of the advertisement.
The metadata characteristic is readable and indicated and carries version 1 of a bounded record:
main and friend discovery tags of 8 bytes and an optional 8-byte pairing locator, at most 256 bytes
in total. The uplink characteristic is written without a response, the downlink notifies and the
control characteristic is written and indicated. A fragment has an 11-byte header with the format
version, the channel, the datagram ID, the datagram length in the first fragment, the fragment number
and the flags; a datagram is at most 1452 bytes and an ATT payload is 20 to 512 bytes. The central
reports the negotiated payload with the control message `0x04`, because the peripheral does not
receive the ATT MTU notification. Two fragments may be in flight per link, and a full window blocks
the writer instead of growing a queue.

Reassembly accepts 8 incomplete datagrams, 64 KiB of payload and 10 s per datagram, and a duplicate
fragment is ignored. A missing fragment loses only its datagram, which QUIC retransmits; an
inconsistent length or order closes the link. Details of the formats, the limits and the platform
backends are in [Bluetooth](bluetooth.md).

Bluetooth discovery is event driven. A text item without a local network path starts one 5 s scan
burst while the radio runs, and the candidates live in memory only. There is no continuous scan, no
persisted Bluetooth address and no hardware identifier in a log or in the local API.


## Session

`core/session` runs the peer protocol on an authenticated connection.

A session starts with `Hello` on the control stream, which is the stream that already carried the
authentication proof. Both sides announce:

- the protocol version, currently `1`, from `core/protocol`;
- the device name, at most 128 bytes;
- the platform;
- the local clipboard policy;
- up to 32 capability names of at most 64 bytes each.

A peer with another version gets the `peer-needs-update` event and the connection is closed with
code `0x10`; the event and the log tell whether the peer is newer, so this client has to be updated,
or older, so the peer has to be updated. A malformed Hello or another protocol violation closes it
with `0x11`, and a handler that panics ends the session with `0x12`, never the process.

### Framing

Every message is a uvarint payload length followed by a protobuf payload. The length is checked
against the limit before the payload is allocated.

| Frame | Limit |
|-------|-------|
| Control message | 1 MiB |
| Stream frame | 2 MiB |

### Control messages

The control stream is bidirectional and carries `ControlMessage` envelopes. The payload variant
selects the handler, and the capability of the peer must allow the action before the handler runs.

| Kind | Capability | Purpose |
|------|------------|---------|
| `hello` | - | protocol version, name, platform, policy |
| `clip-announce` | `receive-clip-announce` | a clipboard item |
| `history-sync` | `sync-history` | the version vector of the history |
| `history-batch` | `sync-history` | history entries the peer misses |
| `have-blob` | `fetch-blob` | asks whether a blob is stored |
| `have-blob-resp` | `fetch-blob` | answers the blob query |
| `share-offer` | authorized by the share service | offers files |
| `share-decision` | none | accepts or rejects an offer |
| `share-cancel` | none | stops a transfer |
| `share-result` | none | reports the outcome to the sender |
| `introduction` | `introduce` | introduces another Personal device |
| `revocation` | `revoke` | revokes a device of the group |
| `gossip-digest` | `introduce` | the trust state of a device |
| `gossip-records` | `introduce` | the trust data a peer lacks |
| `set-peer-policy` | `set-remote-policy` | asks a device to change a confirmation flag |
| `peer-policy` | `set-remote-policy` | reports the confirmation flags of the sender |
| `mediated-offer` | authorized by the mediate service | offers an introduction through the sender |
| `mediated-ready` | authorized by the mediate service | one device accepted before the other sent its keys |
| `mediated-commit` | authorized by the mediate service | ephemeral keys of the device with the lower ID |
| `mediated-finish` | authorized by the mediate service | ephemeral keys of the device with the higher ID |
| `mediated-cancel` | authorized by the mediate service | ends an introduction |
| `mediated-result` | authorized by the mediate service | reports that the new device was stored |

The authentication proof is not a control message: it is a fixed frame that the transport reads
before the session starts, and the `auth-proof` kind exists only to reserve the slot.

The capability matrix lives in `core/trust`. A role decides each action:

| Action | Personal | Personal with flag | Friends |
|--------|----------|--------------------|---------|
| receive-clip-announce | allow | allow | deny |
| apply-clipboard | allow | confirm | deny |
| sync-history | allow | allow | deny |
| fetch-blob | allow | allow | deny |
| receive-share | allow | confirm | confirm |
| receive-files | allow | confirm | confirm |
| introduce, revoke, set-remote-policy | allow | allow | deny |
| mediated-pair | confirm | confirm | confirm |

A message that the matrix denies is dropped and counted as a violation. Three violations end the
session. Clip announcements are also rate limited to 5 per second with a burst of 10.

Image `ClipItem` announcements and image `FileMeta` offers carry a `screenshot` flag. It is metadata
only: the sender does not alter the image bytes. A receiver preserves the flag in history and in
later transfers, and rejects the flag on non-image clipboard items and file offers.

### Streams

Request streams are bidirectional and carry one request with its answer; transfer streams are
unidirectional and carry one transfer. The first frame is a `StreamHeader`:

| Field | Meaning | Limit |
|-------|---------|-------|
| `kind` | request or transfer | required |
| `payload_type` | selects the registered handler | 64 bytes |
| `transfer_id` | groups the streams of one transfer | 128 bytes |

| Payload type | Kind | Handler |
|--------------|------|---------|
| `blob.request` | request | blob transfer service |
| `share.request` | request | share service |

At most 16 request and 32 transfer streams are served at once. A stream header has to arrive within
10 s. A stream releases its slot of the connection only when both directions are closed, so the
session drops the read side of a request once its handler is done.

## Connections

A node keeps exactly one connection per paired device. A simultaneous dial is settled by comparing
device IDs: both sides keep the connection that the device with the lower ID initiated, and that
device dials again when it is online on a connection the other side initiated.

The connection has one of three paths: the local network, Bluetooth or the relay. The path is chosen
per content kind, so the same peer can move between paths when the item changes. Text prefers the
local network, then Bluetooth, then the relay; images, history blobs and files prefer the local
network, then the relay. Bluetooth never takes over a live local network connection, and a relay
connection replaces Bluetooth when a non-text item needs a bearer. A Bluetooth failure never marks
the peer unreachable; it only backs off the Bluetooth attempts.

Addresses come from four places, in this order of preference:

1. a manual address stored with the device;
2. the candidates of mDNS discovery;
3. the address cache of the peer;
4. the relay.

A node dials from the socket of its main listener, so the address a peer connected from is one it
can dial back. A device of an older version dials from an ephemeral port that takes no connections,
so the address of an incoming connection is cached last and only for a host the cache does not know
yet. A dialed address replaces the other ports of its host, which belong to an earlier run. The main
listener port is persisted in `transport.main_port`, so the cached address of a device survives a
restart. A connection attempt stops as soon as the peer connects on its own. After a lost connection
the node reconnects with a delay that doubles from one second up to thirty seconds; for a peer that
stays offline the Android app lets the delay grow to five minutes, because discovery, a network
change and the peer itself bring it back sooner. `NetworkChanged` announces the device again and
retries every offline peer.

The path is chosen per device, so a node runs local network and relay connections side by side: a
phone can keep a laptop in the same network on the local path and reach a desktop elsewhere through
the relay. While a device is online over the relay, the node keeps looking for it in the local
network with a delay that doubles from one second up to thirty seconds; a network change resets the
delay, and discovery dials a device that appears at once. A discovered address remembers the device
that answered there, and it is not dialed for another device while that one is online in the local
network, since the handshake would only find the same device again. A new announcement of the
address clears that record.

## Discovery

`core/discovery` speaks DNS-SD on the local network, without a library, over its own mDNS sockets.

| Service | Type | When |
|---------|------|------|
| main | `_unison._udp.local.` | while the node runs |
| pairing | `_unison-pair._udp.local.` | while a pairing window is open |
| friends | `_unison-friends._udp.local.` | while the Friends search runs |

The announcement carries no name, device ID or role: the TXT record holds `v=1` and, for a service
that has keys, one or more tags. The tags are what a device matches against the keys it knows:

- the main service carries the tag of the Personal group discovery key;
- the friends service carries one tag per Friends pair, derived from the rendezvous key of the pair;
- the pairing service carries no tag, because a device that is open for pairing is not yet trusted.

A tag is an HMAC-SHA-256 of the ten minute epoch, truncated to 8 bytes and written as 13 lowercase
base32 characters. A device accepts the epochs of the previous, the current and the next ten
minutes, so clock skew does not matter and a rotation never breaks discovery for long. A rotation
of the group key accepts the previous key for a transition period.

The service instance name, host name and the query are ordinary DNS-SD; PTR and TXT records live
4500 s, SRV and address records 120 s. Announcements are sent twice, one second apart, and the
epoch and the interface set are re-checked every 30 s. A browser repeats its query one second after
the first one and doubles the pause up to one minute, as RFC 6762 asks, because every query wakes
the phones of the network; a change of the network or of the epoch starts the schedule again.

`LocalNetworkBlocked` reports a process that the system refuses to send on the local network while
loopback still works, which is what macOS does without the local network permission.

## Pairing

`core/pairing` implements the window, the short code and the QR code.

| Limit | Value |
|-------|-------|
| Window | 3 minutes, extendable |
| Exchange timeout | 2 minutes |
| Pending exchanges | 8 |
| Connections per window | 4 per 10 seconds |

A window listens on the local network and on Bluetooth at the same time. Every incoming Bluetooth
link offers its pairing channel to the open window, and the short code flow, the attempt limit and
the pending limit are shared by every bearer, so a Bluetooth pairing is as strong as a local network
pairing. A window whose UDP listener fails still opens on Bluetooth alone.

The short authentication string is computed from the TLS exporter (`unison/1 sas`, 32 bytes) and
the identities of both certificates: six decimal digits and four emoji from a fixed table of 64.
A device between the two gets different codes on the two screens, and a pairing message that names
another identity than the certificate of its connection is refused before a code is shown.

The QR code carries the device ID, the certificate fingerprint, a random one time token, the
addresses of the pairing listener, an optional Bluetooth pairing locator and the role to propose. The
scanning device pins the fingerprint, so it refuses any other certificate, and sends the token with a
request signed by its identity keys. The token belongs to one window, is accepted once and is
replaced after a completed pairing.

A pairing message is a uvarint length and a protobuf payload of at most 64 KiB. The exchange is
`PairRequest`, `PairResponse`, `PairDecision` and `PairAccept`; the last one carries the rendezvous
key of the pair and, for a Personal peer, the discovery key and up to 64 introductions. `PairRequest`
and `PairResponse` carry the protocol version (unset reads as `1`); a mismatch is rejected after
`PairResponse` so both sides log a warning and report which device needs an update. No group data is
sent before both sides accept.

The URI of a code is `unison://pair` with the parameters `v`, `id`, `fp`, `t`, `a`, `bt` and `role`.
It is at most 512 bytes and carries at most four addresses, each an IP address with a port, so the
scanning device connects to the address instead of searching the network. Version 2 adds the optional
`bt` parameter, an 8-byte pairing locator that the showing device publishes in its Bluetooth
metadata: the code then carries a locator, addresses or both, and the scanning device races the
addresses against a Bluetooth search for the locator. The Bluetooth search lasts 5 s, tries at most
4 matching devices and skips a device whose certificate does not match the pin. Version 1 stays
valid, and a code with a locator always uses version 2, so every code has one encoding.

The result of both flows is a trust record: public keys, name, platform, role and the time the
device was last reachable. A pairing window is also the only time the pairing listener exists.

## Domain exchanges

### Clipboard

`clip-announce` carries the item metadata and its representations when the payload is small enough
to travel inline. An item above 64 KiB carries hashes only and the receiver fetches the payload from
the blob protocol. An announcement from a device that Unison wrote itself is ignored on the origin.
A node announces `clip-history-only/1` in Hello. A sender sets `history_only` on `clip-announce`
only for a peer that announced that capability: an allowed item is recorded in the history without
writing the clipboard, downloading its payload or prompting the user. Pause, validation and policy
still apply. For an automatic capture the sender withholds the live announcement to a peer without
the capability.

While a Personal peer is restricted by inactivity, automatic announcements, including history-only
ones, are withheld from it and its incoming history-only announcements are deferred to catch-up.
Incoming clipboard items wait for the local decision, while explicit submissions keep their normal
path.

### History

When a session with a Personal peer opens, both sides send `history-sync` with the version vector of
their history. `history-batch` answers with the entries the peer misses, oldest first, up to 64
entries or 512 KiB per batch and 4096 entries and 16 MiB per exchange, so a large gap is filled over
several exchanges. A vector names the highest sequence accounted for without gaps: an entry recorded
from a live announcement does not move it past missing lower sequences. Payloads are not part of the
exchange: they are fetched as blobs.

A restricted Personal peer pauses the history exchange in both directions: no version vector is
sent or answered and no batch is recorded. Stored entries and the version vector stay intact;
restoring trust resumes the exchange on the connected session.

### Blobs

`have-blob` asks whether a peer stores a blob, `have-blob-resp` answers it with the chunk count. The
payload itself is pulled with `blob.request` streams on the request payload type:

1. the receiver asks for a range of at most 64 chunks, optionally for the tree alone;
2. the answer starts with the Bao tree of the blob, at most 2 MiB; a tree of a blob larger than the
   size the item or the offer announced drops the source before anything is stored;
3. the chunks follow in ascending index order;
4. every chunk is verified against the tree before it is written.

A fetch uses at most 16 sources and 2 concurrent requests per peer, and drops a source that sends a
corrupt, out of order or unexpected frame. The same mechanism serves an accepted share with the
`share.request` payload type and the transfer ID of the offer.

A restricted peer is left out of the sources of a history fetch and its availability answers are
ignored. For a restricted requester `have-blob` reports no blob and `blob.request` streams without a
transfer ID are denied; `share.request` streams stay under the transfer ID and share authorizer.

### Share

The sender offers files with `share-offer`. The trust matrix decides the answer: a Personal peer
without the files flag is accepted at once, a Personal peer with the flag and a Friends peer wait
for the user, and a peer the matrix refuses gets a rejection. The receiver then applies its network
policy to an offer accepted at once, with the total size of the files: above the limit of the
`files` cell, or over the relay while files travel there only on request, the offer waits for the
user, and a `reject` cell declines it. The files are fetched with the sizes of the offer as the
bound. `share-decision` carries the answer,
`share-cancel` stops a transfer from either side and `share-result` reports the outcome back to the
sender.

A restricted Personal peer waits for the local decision on every offer, with policy denials and blob
size limits still applied. An explicit send or acceptance still completes under the same transfer
and size checks, and the sender serves `share.request` for the authorized transfer while restricted.
Approving an offer leaves the restriction in force.

### Trust

`introduction` introduces another Personal device, so pairing with one device of the group is
enough. `revocation` carries a signed revocation, which any Personal device may issue for any
device of the group. `gossip-digest` and `gossip-records` bring a device that was away up to date
with the trust state of the group: a digest carries only the heads of the records, a reply carries
at most 16 records per message and 512 per digest, and a session answers at most 8 digests.
`set-peer-policy` changes the confirmation flags of the peer for the local device, and
`peer-policy` reports the flags of the sender after a change and when a session opens.

Only Personal sessions take part in gossip and history synchronization. A record is applied only
when its issuer is a stored, non-revoked Personal device and its signature and timestamp verify, so
an introduction or a revocation cannot be forged by a Friends device.

### Introduction through a trusted device

`core/mediate` introduces two devices through a paired device that knows both of them. The messages
travel over the two existing sessions, so the exchange needs neither discovery nor a pairing
window. A node announces the capability `mediated-pair/1` in Hello, and a mediator refuses an
endpoint that does not announce it with `ErrUnsupportedPeer`. The protocol version stays `1`, so an
older client keeps working and simply cannot take part.

The endpoints are put in a canonical order by their 32 byte device IDs: the lower one is `X`, the
higher one is `Y`. Both offers carry the same transcript, so the mediator signs it once. Lengths are
explicit big-endian integers, a string is a `uint16` length and its bytes, and the addresses are a
`uint16` count of `uint16` length prefixed strings:

```
offer  = version(1) || session_id(16) || idB(32) || idX(32) || idY(32) || role(1) || expires_at(8)
commit = offer || x25519_X(32) || mlkem_ek_X(1184) || platform_X(1) || name_X || addrs_X
finish = offer || x25519_X(32) || mlkem_ek_X(1184) || x25519_Y(32) || mlkem_ct_Y(1088)
         || platform_Y(1) || name_Y || addrs_Y
```

`X` signs the commit with `mediated-pair-commit`, `Y` signs the finish with
`mediated-pair-finish`, and the mediator signs the offer with `mediated-pair-offer`. Every signature
is hybrid Ed25519 and ML-DSA-65. The finish repeats the ephemeral keys of `X`, so the mediator
cannot replace them on the way, and each endpoint verifies the signature of the other one over the
full transcript before it stores anything.

`X` generates an ephemeral X25519 pair and an ML-KEM-768 key pair, and `Y` generates an X25519 pair
and encapsulates to the ML-KEM key of `X`. Both derive the 32 byte rendezvous key:

```
BLAKE3("unison/1 mediated-rendezvous" || offer || x25519_X || mlkem_ek_X ||
       x25519_Y || mlkem_ct_Y || ss_x25519 || ss_mlkem)
```

The mediator carries the public keys and the transcript but never sees either shared secret, so it
cannot derive the key. The ephemeral private keys and both shared secrets are wiped when the key is
derived or the exchange ends.

The verification code is `BLAKE3("unison/1 mediated-sas" || version || session_id || idB || PK_X ||
PK_Y || role)`, formatted as six digits and four emoji with the table of the pairing code. It covers
both full identity keys, so the two endpoints show the same code only when they agree on the
mediator, on each other and on the role.

The exchange ends with `mediated-result` from `X` after `X` stored the new peer. A refusal, the
deadline or a closed session sends `mediated-cancel` with a reason, and nothing is written to the
trust store. A message that fails validation is dropped, and the exchange then ends at its deadline.
The protocol carries no discovery key, relay address or relay token, and it has no message that lists
the peers of the mediator.

## Limits

| Limit | Value |
|-------|-------|
| Control message | 1 MiB |
| Stream frame | 2 MiB |
| Request streams in flight | 16 |
| Transfer streams in flight | 32 |
| Protocol violations | 3 |
| Clip announcements | 5 per second, burst 10 |
| Stream header timeout | 10 s |
| Hello timeout | 10 s |
| Session events buffered | 16 |
| Mediated exchanges per mediator | 4, one per pair |
| Pending mediated offers | 4, 2 per mediator |
| Mediated offers from one mediator | 1 per 15 s, burst 2 |
| Mediated exchange lifetime | 3 min |
| Remembered exchange ids | 256 for 10 min |
| Address hints in a mediated message | 4, 64 bytes each |
