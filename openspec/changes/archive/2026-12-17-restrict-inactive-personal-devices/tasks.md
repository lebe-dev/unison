# Tasks

## 1. Presence and Session Admission

- [x] 1.1 Add validated threshold storage and migrate existing trust records with contact and restriction fields. Verify the 7-day default, custom values across restarts, invalid input, and the migration of existing and newly paired peers in store tests.
- [x] 1.2 Checkpoint contact for live authenticated Personal sessions and record the end of the last active session. With a controlled clock, verify long sessions, brief reconnects, transport handovers, stale session callbacks, and restart from a checkpoint.
- [x] 1.3 Evaluate and persist restrictions before session dispatch on all transports. Verify the exact threshold boundary, immediate incoming requests, concurrent reconnects, and storage failure handling. Document contact and admission behavior in both versions of the core architecture guide.

## 2. Restricted Exchange

- [x] 2.1 Gate automatic clipboard sends on regular links and the deferred Bluetooth path. Verify with tests that a returning restricted peer receives no automatic announcement and other Personal peers still receive theirs. If `clipboard-auto-apply` is present, verify that restriction suppresses outbound history-only announcements and defers inbound history-only announcements to catch-up.
- [x] 2.2 Use the existing confirmation flows for incoming clipboard items and new file offers. Verify that clipboard Apply and file Accept work per item, stricter policy and transport denials still apply, and approval leaves the peer restricted.
- [x] 2.3 Gate history sync initiation, responses, batch acceptance, and background payload access. Verify that the history and availability handlers respect the restriction, and that shared-history payload requests are denied while an explicit authorized transfer still completes. Update both versions of the relevant architecture guides and verify the documented exchange paths against the tests.

## 3. Local Controls and Restoration

- [x] 3.1 Expose the threshold, restricted status, and local restoration action through the existing local settings and device API. Verify request validation, persistence, unchanged saved confirmation flags, and that remote confirmation updates cannot remove a restriction. Document the local API changes in both languages.
- [x] 3.2 Resume history sync after successful restoration and publish the new device state. Verify that an already connected peer catches up under the saved policy, including when its transport changes during restoration.
- [x] 3.3 Add threshold settings, restricted status, and the restore action to the desktop, Android, and CLI device interfaces. Verify that clients show the local state and clear it only after a successful restore. Update the English and Russian device guides with the setting and restoration flow.

## 4. Integration

- [x] 4.1 Run a two-device reconnect scenario covering a custom threshold, daemon restart, restricted clipboard, files and history, explicit send, and history catch-up after restoration. Verify the unaffected behavior of another Personal peer and a Friends peer, then run `just lint` and `just test`.
