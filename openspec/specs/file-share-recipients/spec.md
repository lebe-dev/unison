# file-share-recipients Specification

## Purpose

Remember the recipient checkboxes confirmed by the sender so repeated file shares can reuse the same selection.

## Requirements

### Requirement: Restore file share checkboxes

The desktop Transfers file picker, the macOS system share flow, and the Android file share target SHALL restore the confirmed recipient selection for the local sending device by recipient device ID after app restarts and device reboots. The desktop entry points SHALL share one selection.

#### Scenario: Share files again after restarting
- **GIVEN** the sender confirmed only device A while devices A and B were available
- **WHEN** the sender restarts the app or reboots the sending device and opens a new file share
- **THEN** device A is checked and device B is unchecked

#### Scenario: Switch desktop entry points
- **GIVEN** the sender confirmed a selection through the macOS system share sheet
- **WHEN** the sender chooses files in Transfers on the same app installation
- **THEN** the checkboxes reflect that selection

#### Scenario: Open a share for the first time
- **WHEN** the sender opens a file share without a saved selection
- **THEN** desktop checks all online paired devices eligible for the file share
- **AND** Android checks online Personal devices and leaves Friends devices unchecked

#### Scenario: Device names change
- **GIVEN** a remembered recipient has been renamed and a different device has the recipient's old name
- **WHEN** both devices are available in a new file share
- **THEN** the renamed recipient is checked and the other device is unchecked unless its own ID was saved

### Requirement: Save on Send

The file share picker SHALL save its checked paired recipients locally when the user presses Send with at least one eligible recipient. It SHALL save the selection at confirmation even if the transfer later fails. Closing, clearing, or replacing an unconfirmed draft SHALL preserve the last confirmed selection.

#### Scenario: Adjust selection and send
- **GIVEN** devices A and B were previously confirmed
- **WHEN** the sender unchecks B and presses Send
- **THEN** the next file share opens with A checked and B unchecked

#### Scenario: Cancel changes
- **GIVEN** device A was previously confirmed
- **WHEN** the sender checks B and closes or clears the draft without pressing Send
- **THEN** the next file share restores the confirmed selection containing only A

#### Scenario: A send reports an error
- **WHEN** the sender confirms an eligible selection and the send later reports an error
- **THEN** the next file share restores the selection confirmed by that Send

### Requirement: Require eligible recipients and explicit confirmation

A file share SHALL send only after explicit confirmation and only to checked recipients currently eligible for that share. A temporarily offline paired recipient SHALL retain its checked preference. A new device ID SHALL start unchecked when a saved selection exists.

#### Scenario: A remembered recipient temporarily goes offline
- **GIVEN** the sender confirmed devices A and B
- **WHEN** the sender opens a new share and presses Send while only A is online
- **THEN** only A is sent the files
- **AND** B is checked on a subsequent share once it is online again

#### Scenario: No remembered recipient is eligible
- **GIVEN** all remembered recipients are offline, removed, or revoked and another device is online
- **WHEN** the sender opens a new share
- **THEN** the other device is unchecked
- **AND** sending requires the sender to check an eligible device and press Send

### Requirement: Purge removed recipients

After a successful device removal or a refresh that confirms a recipient is no longer paired or is revoked, the client SHALL delete the recipient ID from durable storage and any in-memory selection, including an open draft. Cleanup SHALL also run outside the share picker. A failed or incomplete status read SHALL preserve the saved selection.

#### Scenario: Remove a remembered device outside the picker
- **GIVEN** the sender saved A and B
- **WHEN** the sender removes B from Devices while the file share picker is closed
- **THEN** the persisted selection contains only A without requiring another share

#### Scenario: Observe a removal while a draft is open
- **GIVEN** A is saved and checked in an open draft
- **WHEN** a paired-device refresh reports that A was removed or revoked
- **THEN** both the saved selection and the draft drop A
- **AND** a subsequent re-pairing does not restore A's checkmark

#### Scenario: Remove the only saved recipient
- **GIVEN** A is the only saved recipient and B is online
- **WHEN** the client confirms A's removal
- **THEN** the saved selection contains no recipient IDs
- **AND** B remains unchecked when the next share opens

#### Scenario: Status is unavailable
- **WHEN** a status read fails or the core is stopped
- **THEN** no saved recipient is removed based on that result

### Requirement: Limit the preference to the local file share picker

The remembered selection SHALL be local to the sending device and SHALL apply only to the file share checkbox picker.

#### Scenario: Use another sending device
- **GIVEN** the sender confirms a selection on one device
- **WHEN** the sender opens a file share on another device
- **THEN** the other device uses its own selection or its first-share defaults

#### Scenario: Share text or send to an explicit recipient
- **WHEN** the sender shares text or sends a file through a flow with an explicitly chosen recipient and no file share checkboxes
- **THEN** that flow uses its existing recipient rules
- **AND** the saved file share checkboxes stay the same
