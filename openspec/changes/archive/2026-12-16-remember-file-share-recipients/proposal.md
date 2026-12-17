# Proposal

## Why

People who share files with the same devices repeatedly have to set the same recipient checkboxes for every share. Restoring their most recent confirmed selection removes that repeated work.

## What Changes

- Restore the last confirmed recipient selection in the desktop file picker on macOS, Linux, and Windows, in the macOS share sheet flow, and in the Android file share target.
- Persist the selection on the sending device when the user presses Send with eligible recipients. Restore it after restarting the app or rebooting the device. Canceling or clearing a draft keeps the last confirmed selection.
- Delete removed or revoked recipient IDs from the saved preference and the active draft when the client learns of the removal. Preserve selections for paired devices that are temporarily offline.
- Preserve the existing defaults for the first share and require an explicit Send for each share.

## Capabilities

### New Capabilities

- `file-share-recipients` covers remembering recipient checkboxes in file share drafts on every platform with that picker.

### Modified Capabilities

## Impact

- The desktop Transfers screen and macOS share extension use the same selection. Android uses its file share activity.
- The preference belongs to the local app. Direct sends with explicit recipients, including CLI `--to`, and text sharing are outside the checkbox flow.
