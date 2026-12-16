package node

import (
	"context"
	"fmt"

	"github.com/lebe-dev/unison/core/store"
)

// SettingSentryEnabled is the settings key of the consent to report errors.
const SettingSentryEnabled = "sentry.enabled"

// SettingStripTracking is the settings key of the removal of the advertising
// parameters of the URLs in text items.
const SettingStripTracking = "clipboard.strip_tracking"

// DefaultStripTracking is whether a device removes the advertising parameters
// of the URLs in text items before it stores and announces them.
const DefaultStripTracking = true

// SettingBluetoothEnabled is the settings key of the Bluetooth path.
const SettingBluetoothEnabled = "bluetooth.enabled"

// DefaultBluetoothEnabled is the state of the Bluetooth path on a device that
// never turned it on.
const DefaultBluetoothEnabled = false

// SettingBluetoothPreferText is the settings key of the preference of text over
// the relay when the Bluetooth path is available.
const SettingBluetoothPreferText = "bluetooth.prefer_text"

// DefaultBluetoothPreferText is whether a device sends text over Bluetooth
// instead of the relay.
const DefaultBluetoothPreferText = true

// SentryEnabled returns the stored consent to report errors. Before the node
// starts the store is opened for the lookup, so a startup failure is reported
// for a user who already granted the consent.
func (n *Node) SentryEnabled(ctx context.Context) (bool, error) {
	db := n.db
	if db == nil {
		migrations, err := migrationSet()
		if err != nil {
			return false, fmt.Errorf("node: read the sentry consent: %w", err)
		}
		db, err = store.Open(ctx, store.Options{
			Dir:        n.cfg.DataDir,
			Keystore:   n.cfg.Keystore,
			Migrations: migrations,
		})
		if err != nil {
			return false, fmt.Errorf("node: read the sentry consent: %w", err)
		}
		defer func() { _ = db.Close() }()
	}

	enabled, err := db.Settings().GetBool(ctx, SettingSentryEnabled, false)
	if err != nil {
		return false, fmt.Errorf("node: read the sentry consent: %w", err)
	}
	return enabled, nil
}

// StripTracking reports whether the URLs in text items lose their advertising
// parameters.
func (n *Node) StripTracking(ctx context.Context) (bool, error) {
	enabled, err := n.db.Settings().GetBool(ctx, SettingStripTracking, DefaultStripTracking)
	if err != nil {
		return false, fmt.Errorf("node: read the tracking setting: %w", err)
	}
	return enabled, nil
}

// SetStripTracking stores the removal of the advertising parameters of the
// URLs in text items. The next captured and applied item uses the new value.
func (n *Node) SetStripTracking(ctx context.Context, enabled bool) error {
	if err := n.db.Settings().SetBool(ctx, SettingStripTracking, enabled); err != nil {
		return fmt.Errorf("node: store the tracking setting: %w", err)
	}
	if n.clip != nil {
		n.clip.SetStripTracking(enabled)
	}
	n.log.Info("URL tracking parameters setting changed", "enabled", enabled)
	return nil
}

// BluetoothEnabled reports whether the Bluetooth path is enabled. The path is
// off on a device that never turned it on.
func (n *Node) BluetoothEnabled(ctx context.Context) (bool, error) {
	enabled, err := n.db.Settings().GetBool(ctx, SettingBluetoothEnabled, DefaultBluetoothEnabled)
	if err != nil {
		return false, fmt.Errorf("node: read the Bluetooth setting: %w", err)
	}
	return enabled, nil
}

// SetBluetoothEnabled stores whether the Bluetooth path may be used. A disabled
// path keeps LAN and relay unchanged: the radio session stops and the Bluetooth
// bearer disappears, while an enabled one starts when the radio is ready.
func (n *Node) SetBluetoothEnabled(ctx context.Context, enabled bool) error {
	if err := n.db.Settings().SetBool(ctx, SettingBluetoothEnabled, enabled); err != nil {
		return fmt.Errorf("node: store the Bluetooth setting: %w", err)
	}
	if !enabled {
		n.closeBluetoothPairing()
		n.stopBluetoothSession()
	}
	n.wakeBluetooth()
	n.log.Info("Bluetooth setting changed", "enabled", enabled)
	n.reportBluetooth(ctx)
	return nil
}

// BluetoothPreferText reports whether text uses Bluetooth instead of the relay
// when no local network is available.
func (n *Node) BluetoothPreferText(ctx context.Context) (bool, error) {
	prefer, err := n.db.Settings().GetBool(ctx, SettingBluetoothPreferText, DefaultBluetoothPreferText)
	if err != nil {
		return false, fmt.Errorf("node: read the Bluetooth text preference: %w", err)
	}
	return prefer, nil
}

// SetBluetoothPreferText stores whether text uses Bluetooth instead of the
// relay. A false value keeps text on the relay when no local network is
// available.
func (n *Node) SetBluetoothPreferText(ctx context.Context, prefer bool) error {
	if err := n.db.Settings().SetBool(ctx, SettingBluetoothPreferText, prefer); err != nil {
		return fmt.Errorf("node: store the Bluetooth text preference: %w", err)
	}
	n.log.Info("Bluetooth text preference changed", "prefer_text", prefer)
	n.reportBluetooth(ctx)
	return nil
}

// InactivityThresholdDays returns the stored inactivity threshold of Personal
// devices in positive whole days.
func (n *Node) InactivityThresholdDays(ctx context.Context) (int, error) {
	if err := n.usable(); err != nil {
		return 0, err
	}
	days, err := n.trust.InactivityThresholdDays(ctx)
	if err != nil {
		return 0, fmt.Errorf("node: read the inactivity threshold: %w", err)
	}
	return days, nil
}

// SetInactivityThresholdDays stores the inactivity threshold of Personal
// devices in positive whole days. A change applies to later admissions; the
// existing restrictions stay in force.
func (n *Node) SetInactivityThresholdDays(ctx context.Context, days int) error {
	if err := n.usable(); err != nil {
		return err
	}
	if err := n.trust.SetInactivityThresholdDays(ctx, days); err != nil {
		return fmt.Errorf("node: store the inactivity threshold: %w", err)
	}
	n.log.Info("inactivity threshold changed", "days", days)
	return nil
}
