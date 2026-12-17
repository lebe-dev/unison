# personal-device-inactivity Specification

## Purpose

Limit automatic data exchange when a paired Personal device reconnects after prolonged inactivity. Let the local user restore normal exchange when ready.

## Requirements

### Requirement: Configurable inactivity threshold

The local device SHALL use one inactivity threshold, in positive whole days, for all paired Personal devices. The default SHALL be 7 days. The threshold SHALL be applied to elapsed time since the last confirmed contact when a device reconnects.

#### Scenario: A device reaches the threshold

- **GIVEN** a threshold of 7 days
- **WHEN** a Personal device reconnects after 7 days without contact
- **THEN** restricted mode applies before automatic exchange begins

#### Scenario: A device reconnects shortly after a long session

- **WHEN** a Personal device reconnects after a brief interruption of a session that lasted longer than the threshold
- **THEN** the session duration does not count as inactivity

#### Scenario: The user changes the threshold

- **WHEN** the local user saves a different positive threshold
- **THEN** subsequent reconnects use that threshold, including after a restart
- **AND** existing restrictions remain in force

### Requirement: Restricted automatic exchange

While a Personal device is restricted, the local device SHALL suppress automatic clipboard announcements, pause background history exchange in both directions, and deny the peer access to shared history payloads. Explicit sends to the restricted device SHALL remain available under the normal transfer rules.

#### Scenario: A restricted device reconnects

- **WHEN** a restricted Personal device opens a new connection or changes transport
- **THEN** it receives no automatic clipboard announcements or shared history
- **AND** it cannot retrieve payloads through shared history

#### Scenario: The local user sends selected content

- **WHEN** the local user explicitly sends selected content to a restricted device over a supported connection
- **THEN** only that transfer proceeds under the existing transfer rules
- **AND** the device remains restricted

### Requirement: Confirmation for incoming content

While a Personal device is restricted, the local device SHALL require the user's confirmation for each incoming clipboard item before applying it and for each incoming file offer before downloading it. Existing role and transport denials SHALL still apply.

#### Scenario: A restricted device sends content

- **GIVEN** the local settings would normally accept the content automatically
- **WHEN** a restricted device announces a clipboard item for application or offers files
- **THEN** each item or offer waits for the corresponding local user action
- **AND** receiving one item or offer does not approve another or restore trust

### Requirement: Explicit restoration of normal exchange

The local device SHALL show which Personal devices are restricted and provide a local action to restore trust. A restriction SHALL persist across restarts, subsequent contact, and confirmation setting changes. Restoring trust SHALL resume exchange under the user's saved settings and sync available history.

#### Scenario: A restricted device remains restricted after contact

- **WHEN** the device reconnects again or requests changes to confirmation flags
- **THEN** automatic exchange remains restricted

#### Scenario: The local user restores trust

- **WHEN** the local user restores trust for the restricted device
- **THEN** normal exchange resumes under the saved settings
- **AND** history sync includes available entries from the inactive period
