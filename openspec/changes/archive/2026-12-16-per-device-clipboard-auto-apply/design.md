# Design

## Context

The clipboard pipeline records captured items before announcing them. A live announcement can update the remote system clipboard. Reconnect history sync records entries without applying them. See [proposal.md](proposal.md) for the user-facing behavior.

## Goals

- Enforce the setting at the sender while preserving the receiver's network, pause, and trust policies.
- Use the same history item and payload references for live delivery, catch-up, and manual copy.

## Decisions

### Store the preference locally for each recipient

Store a disabled flag keyed by the paired Personal device ID. An absent flag allows automatic apply. Expose the setting through the local device API, the desktop Devices screen, and the CLI. Apply changes to subsequent captures without reconnecting the recipient. A receiver-side setting would require the recipient to be available to edit it. The existing remote confirmation controls request a user decision and serve a different purpose.

### Carry the delivery mode on the announcement

Distinguish watcher captures from explicit submission at the pipeline entry points. Use the setting for watcher captures, including files captured from the clipboard. Explicit clipboard submission and file offers retain their normal paths.

For a recipient that advertises support in the session handshake, mark the announcement for history only. Carry the mode on `ClipAnnounce` so the saved item and history exchange keep their existing format. The receiving pipeline retains its pause and rejection checks. Allowed announcements marked for history only record the item without writing the clipboard, downloading files automatically, or requesting confirmation. An immediate announcement uses the existing per-session clipboard rate limit. Sending unsolicited history batches for every capture would consume the reconnect exchange budget.

### Fall back to history sync for older recipients

For a recipient without the capability, omit the automatic announcement while the setting is off. The standard history exchange delivers the entry on reconnect, with the same expiration and availability rules as other history. An older recipient could ignore a new field on a normal announcement and apply the item, so the sender sends that field only after checking support.

## Risks / Trade-offs

- A failed announcement or disconnect can delay visibility until history catch-up. Keep the saved entry eligible for the normal history exchange.
- History sync tracks the highest sequence per origin. Verify that catch-up still delivers missed entries when a new live entry is recorded during reconnect, including when a recipient runs an older version and the sender re-enables automatic updates.

## Migration Plan

Existing and newly paired devices start with automatic apply enabled. Upgrade senders to configure the switch, and upgrade recipients for immediate history-only delivery. When rolling back a sender, automatic clipboard updates follow the behavior of the installed version.
