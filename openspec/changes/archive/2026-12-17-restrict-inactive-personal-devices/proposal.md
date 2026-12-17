# Proposal

## Why

A Personal device that returns after a long absence can immediately receive clipboard contents and history. It can also trigger clipboard updates and file downloads without a new decision from the local user.

## What Changes

- Add a local inactivity threshold for all paired Personal devices, configurable in days and set to 7 days by default. Measure inactivity from the last confirmed contact.
- Put a Personal device in restricted mode when it reconnects after reaching the threshold. Apply the restrictions before any automatic exchange can start, and keep them active until the local user explicitly restores trust.
- Pause automatic clipboard sending, background history sync, and access to history payloads for the restricted device. Keep manual sending available.
- Require confirmation for each incoming clipboard item before applying it and for each incoming file offer before downloading its files.
- Resume normal exchange under the user's existing confirmation settings after trust is restored, including sync of available history from the inactive period.

## Capabilities

### New Capabilities

- `personal-device-inactivity`: Restrict automatic clipboard, history, and file exchange with Personal devices after prolonged inactivity and let the local user restore normal exchange.

### Modified Capabilities

## Impact

- Core device presence and trust, session authorization, clipboard and file handling, history sync, and history payload access.
- Local settings and device controls for configuring the threshold, showing restricted status, and restoring trust.
