# Proposal

## Why

Copying on one device can overwrite a clipboard the user is still using on another device. Users need to control which personal devices update their clipboard automatically while keeping the shared history available on every personal device.

## What Changes

- Add an "Automatically update clipboard on this device" switch to each personal device's details. It controls copies sent from the current device to that recipient and is enabled by default.
- Save the setting on the sending device so it can be changed while the recipient is offline.
- With the switch off, automatically captured items are available from the recipient's history without replacing its system clipboard. Online recipients that support history-only delivery receive entries as they are captured. Offline recipients and older versions catch up on reconnect. Users can copy an entry from history whenever they need it.
- Keep explicit file transfers and clipboard sync in the reverse direction available.

## Capabilities

### New Capabilities

- `clipboard-auto-apply` covers per-recipient control of automatic clipboard updates and continued access to shared history.

### Modified Capabilities

## Impact

- Personal device settings and their local API.
- Clipboard delivery and history synchronization between personal devices.
