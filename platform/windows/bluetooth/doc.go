// Package bluetooth provides the Windows Bluetooth radio, adapter and state
// layer. It selects the local adapter, reports its protocol roles and radio
// state, and delivers state changes without opening a session.
//
// Every WinRT handle stays in the windows build; the rest of the package works
// with plain Go values.
package bluetooth
