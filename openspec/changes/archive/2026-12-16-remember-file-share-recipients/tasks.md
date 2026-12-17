# Tasks

## 1. Desktop

- [x] 1.1 Store recipient IDs per local device and restore them through `transfers.offer` after daemon status loads. Use the same path for Transfers and macOS share events. Cover first-share defaults, app reload, and a share received during startup in the desktop tests.
- [x] 1.2 Save on Send in `sendDraft`, keep Clear local to the draft, and derive both button availability and outgoing IDs from eligible checked devices. Cover send failure, no eligible target, offline reconnect, revoked peers, incoming replacement drafts, and direct tray or history sends in the desktop tests. Update the English and Russian desktop architecture pages and run `just desktop-test` and `just lint-desktop`.
- [x] 1.3 Prune saved and in-memory IDs on successful removal from Devices and on complete daemon status refreshes. Verify durable cleanup with the picker closed, draft cleanup on revocation, and preservation on failed refresh or temporary disconnection in the desktop tests.

## 2. Android

- [x] 2.1 Store recipient IDs per local device in app-private preferences and restore them in `ShareActivity` for file shares. Preserve active edits on recreation and initialize a fresh draft for a new share intent. Cover absent preferences, Personal and Friends defaults, and reinitialization using the Android tests.
- [x] 2.2 Save on Send and pass only checked eligible device IDs to `ShareSender`. Cover cancellation, send failure, offline and revoked peers, an empty outgoing selection, and text share isolation using the Android tests. Update the English and Russian Android architecture pages and run `just android-test` and `just android-test-ui`.
- [x] 2.3 Share preference cleanup between app state and `ShareActivity`. Verify that device removal with the picker closed deletes the stored ID, recreation cannot restore it, an offline paired device retains its selection, and pruning the last ID preserves a saved empty set.

## 3. Platform verification

- [ ] 3.1 On macOS, Linux, Windows, and Android, confirm a subset of recipients and reopen the file picker after both an app restart and a device reboot. Verify the same subset is checked and a canceled edit does not replace it. Remove a saved recipient from Devices with the picker closed and verify it stays cleared after reopening. On macOS, verify the system share sheet and Transfers use the same selection in both directions.
