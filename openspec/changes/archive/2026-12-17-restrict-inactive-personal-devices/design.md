# Design

## Context

See [proposal.md](proposal.md) for the scope. The node shares one link per peer across LAN, relay, and Bluetooth. `LastSeenAt` is written when a session opens, while the session starts handling messages before the link publishes its online state. Live clipboard announcements, history exchange, and payload serving have separate entry points. The clipboard and file services already have local confirmation flows.

## Goals / Non-Goals

- Enforce one local restriction across all transports, including the first message on a reconnecting or replacement session.
- Keep restrictions independent of saved confirmation flags and compatible with existing peers and the existing wire protocol.
- Keep the trust decision local to each pair. Group-wide trust changes and control of copies already held by another device are outside this design.

## Decisions

### Persist contact and restriction together

Keep a local restriction marker and the last confirmed contact in the trust store. Use the node clock. Checkpoint healthy authenticated sessions at a bounded interval and save contact when the last active session ends. Use the live link state for continuity during a transport handover. A crash can make the stored contact older by up to the checkpoint interval. A discovery result, failed handshake, or contact reported by another device does not refresh it.

Serialize admission and restoration per peer. At successful handshake completion, compare the prior contact with the configured threshold before recording the new contact. Persist a newly applicable restriction and the contact update atomically. Check live-session continuity and link generation so a superseded connection cannot overwrite the current state. If a contact timestamp is unusable or in the future, use the restricted state when admitting a previously paired peer. If the admission decision cannot be read or saved, close the session before it can exchange user data.

Expose a post-handshake admission step before the session starts processing application messages. Make the admitted state and authenticated transport available to handlers at that point. `attachRelease` after `Session.Open` runs too late to gate the first incoming requests. A calculation based only on the latest timestamp would lose the restriction on the next reconnect.

### Apply the restriction at the exchange boundaries

Use one effective per-peer restriction check from the node. Apply it to automatic clipboard sends in both the regular announcement path and the Bluetooth deferred-send path. For incoming clipboard items and file offers, convert an automatic outcome into a confirmation using the existing clipboard Apply and file Accept flows. Preserve existing denials, size limits, and transport limits. An explicit local Apply may fetch the selected item's payload.

Gate history sync initiation, responses to peer sync requests, and incoming batches. Keep version vectors and stored entries intact while exchange is paused. Deny history payload availability and serving for the restricted requester, and exclude restricted peers as sources for background payload fetching. Keep explicit file transfers under their existing peer, transfer, and payload checks. Pausing only sync initiation would still allow unsolicited batches, responses to peer requests, and separate payload access. Restricting the entire session would also disable explicit sends and the existing confirmation flows.

If `clipboard-auto-apply` also lands, evaluate the inactivity restriction before choosing live or history-only delivery. Suppress both outbound watcher modes for restricted recipients. During restriction, defer inbound history-only announcements to catch-up after restoration so they retain their history-only behavior. Explicit submissions retain their normal path and the restricted receiver's confirmation rules still apply.

### Expose a local setting and a local restoration action

Use the existing settings store, local API, and settings clients for a validated positive whole-day threshold with a default of 7. Apply changes to future admissions. Expose restricted status in the local device data and a dedicated local action to restore trust on the connected peer. Signed remote confirmation requests remain subject to their existing authorization and cannot remove this restriction.

Commit restoration before exposing normal exchange, refresh device state, and initiate history sync on the current session. If the session changes during restoration, the next admitted session uses the committed state and starts sync. Existing saved confirmation flags determine the ordinary behavior after restoration. Keeping this state separate from the flags allows both policies to be applied independently.

## Risks / Trade-offs

- A crash can move the inferred start of inactivity earlier. Bounded checkpoints limit that error, and an uninterrupted active link never accrues inactivity.
- Older contact records can predate the end of a long session. Seed contact from the available local timestamp and apply the normal threshold on the first reconnect. The user can restore trust through the same local action.
- Both ends can independently restrict the same pair. Each end controls its own exchange and requires its own restoration. Normal history sync completes once both ends permit it.
- History restored after approval is limited to retained entries and available payloads. Existing expiry and deletion rules continue to apply.

## Migration Plan

Add the trust fields through the existing store migration mechanism. Seed contact from the stored `LastSeenAt` for existing peers and leave the threshold unset so the default applies. Ship the core policy and local controls together. Rollback to an older binary removes inactivity enforcement.
