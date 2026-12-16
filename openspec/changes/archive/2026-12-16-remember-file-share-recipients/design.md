# Design

## Context

See [proposal.md](proposal.md) for the scope and [the specification](specs/file-share-recipients/spec.md) for the behavior. Desktop file-picker and macOS share events both call `transfers.offer`. The macOS event can arrive before daemon status is available. Android's `ShareActivity` initializes the recipient checkboxes from core status and reuses the activity for new share intents.

## Goals / Non-Goals

**Goals**

- Keep both pickers consistent across app restarts and status refreshes.
- Use stable recipient IDs and current device eligibility.

**Non-Goals**

- Cross-device preference sync, settings-file import or export, and new OS share integrations.
- Changes to the daemon, mobile binding, transfer protocol, and explicit-recipient flows.

## Decisions

### Keep the preference in each app

Use the existing desktop `localStorage` pattern and Android app-private `SharedPreferences` for storage that survives app restarts and device reboots. Key the selection by the local device ID reported in status and store a set of peer IDs. Distinguish an absent record from a saved empty set. Complete the Android preference write off the UI thread before closing the picker. The shared desktop frontend delivers the change across desktop packages.

### Remove stale IDs when the paired-device list changes

Give each app a single preference owner shared by its Devices and file-share flows. After a successful local revoke, delete that ID immediately from the preference and any cached selection. Also reconcile with successful, complete status snapshots from the running core, even when the picker is closed. Use desktop daemon refreshes and Android app-state and share-activity refreshes. Intersect with paired, non-revoked IDs regardless of reachability and write the cleaned set back to disk. Keep a saved empty set if the last ID is pruned so first-share defaults cannot preselect other devices.

Apply the same removal to an active draft. Serialize preference updates and guard against stale status responses or overlapping Sends reintroducing an ID after cleanup. Treat failed, loading, and stopped status as unknown. A running status with an empty paired list is a valid snapshot and clears every saved ID.

### Initialize once per draft

On desktop, stage the files and initialize checkboxes after the first usable daemon status for the draft. On Android, initialize after a successful core status read. Use remembered paired, non-revoked peers, including offline peers, when a record exists. Use the platform's first-share defaults when the record is absent. Keep pending checkbox edits across refreshes and Android activity recreation. Reset the draft for a replacement file share intent and ignore stale loads from the previous draft. Desktop can keep offline rows hidden. Android can display saved offline selections as disabled checkboxes.

### Capture the selection at confirmation

When Send is valid, capture the draft and the latest eligible recipient set. Store the checked paired, non-revoked IDs, including offline selections, and submit only the checked online IDs. Guard the send when that online set is empty. In particular, the mobile binding interprets an empty recipient list as a request to choose recipients. Save before dispatch so transfer errors and partial outcomes have no effect on the confirmed preference. Keep that preference independent of draft cleanup and bind in-flight results to the draft they started from. Saving during toggles would commit canceled edits, and saving on transfer completion would make the next draft depend on transfer results.

## Risks / Trade-offs

- A remembered group can be entirely offline. Keep Send disabled until an eligible device is checked.
- An initial load can fail or arrive late. Keep initialization pending until a usable status is available so neither missing status nor an empty list from a failure overwrites the preference.
- Local state can be unavailable or malformed. Fall back to the first-share defaults when the record cannot be read, and allow an otherwise valid explicit send if writing the preference fails.

## Migration Plan

The preference is created on the first confirmed file share. Existing installations use their platform defaults until then. A rollback can ignore the stored preference.
