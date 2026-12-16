# Tasks

## 1. Local device preference

- [x] 1.1 Persist the automatic update preference per Personal recipient and expose it through the local device API. Verify the enabled default, an offline update, persistence after restart, and rejection of invalid recipients.

## 2. Clipboard delivery

- [x] 2.1 Distinguish automatic captures from explicit clipboard submissions and select the delivery mode per recipient using the live preference. Verify that explicit submits and other recipients still follow normal delivery.
- [x] 2.2 Advertise support for history-only announcements and record accepted entries through the receiving pipeline. Verify that text and images appear in history while the clipboard is preserved, captured files do not start downloads, no apply prompt appears, manual copy works, and pause and rejection rules still apply.
- [x] 2.3 Use normal history reconciliation for offline and older recipients. Verify that older recipients never receive an apply-capable announcement for a disabled capture, that missed entries survive catch-up alongside live delivery, and that re-enabling affects subsequent captures only.

## 3. Device controls and documentation

- [x] 3.1 Add the switch to Personal device details on the desktop. Verify the displayed value, changes for an offline recipient, and error recovery on an unsuccessful update.
- [x] 3.2 Expose the preference in the CLI and document desktop and CLI usage, including older recipients, in both language versions. Verify that the documented CLI commands can read and change the preference.
