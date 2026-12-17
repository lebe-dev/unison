# clipboard-auto-apply Specification

## Purpose

Lets users control which personal devices automatically update their system clipboard while keeping shared history available to those devices.

## Requirements

### Requirement: Per-recipient automatic clipboard preference

The sender SHALL persist a separate automatic clipboard preference for each paired Personal recipient and allow the user to change it while the recipient is offline. Automatic updates SHALL be enabled by default.

#### Scenario: An existing or newly paired recipient uses the default

- **WHEN** the user has not set a preference for a Personal recipient
- **THEN** automatically captured items follow the normal clipboard delivery behavior for that recipient.

#### Scenario: Change the preference while the recipient is offline

- **WHEN** the user disables automatic updates for an offline recipient and restarts the sender
- **THEN** the sender retains the preference and uses it for subsequent captures.
- **AND** the preference for other recipients and delivery in the reverse direction are unaffected.

### Requirement: History access with automatic updates disabled

With automatic updates disabled for a recipient, automatically captured items SHALL remain available through shared history. Automatic delivery SHALL leave the recipient's system clipboard as it was and SHALL honor its existing pause, network, and trust policies.

#### Scenario: A supported recipient is online

- **WHEN** the sender captures an item and the online recipient supports history-only delivery
- **THEN** the allowed item appears in the recipient's history without waiting for reconnection.
- **AND** the recipient preserves its clipboard and does not prompt to apply the item.

#### Scenario: The recipient was offline

- **WHEN** the recipient reconnects after missing a capture
- **THEN** the item becomes available through normal history reconciliation without being applied to its clipboard.

#### Scenario: The recipient runs an older version

- **WHEN** the sender captures an item and the recipient lacks support for immediate history-only delivery
- **THEN** the sender withholds the live clipboard announcement to that recipient.
- **AND** the item becomes available through normal history reconciliation on reconnect.

#### Scenario: Copy an item manually

- **WHEN** the user copies a shared entry from history on the recipient
- **THEN** the recipient applies the entry using the normal history copy behavior.

### Requirement: Preference scope and re-enabling

The preference SHALL apply to automatically captured clipboard content from the sender. Explicit clipboard submissions and file transfers SHALL retain their normal behavior.

#### Scenario: Re-enable automatic updates

- **WHEN** the user re-enables automatic updates for the recipient
- **THEN** subsequent captures follow normal clipboard delivery.
- **AND** entries already delivered to history are not applied retroactively.

#### Scenario: Send content explicitly

- **WHEN** the user explicitly submits clipboard content or offers a file
- **THEN** the explicit action follows its normal delivery and confirmation rules.
