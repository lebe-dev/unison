package trust

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/store"
)

// Inactivity policy defaults and limits.
const (
	// InactivityThresholdKey is the settings key of the inactivity threshold
	// in whole days. An absent key uses the default.
	InactivityThresholdKey = "trust.inactivity_threshold_days"
	// DefaultInactivityThresholdDays is the default inactivity threshold.
	DefaultInactivityThresholdDays = 7
	// MaxInactivityThresholdDays bounds the threshold to a positive whole
	// number of days that fits in a time.Duration.
	MaxInactivityThresholdDays = 106751
)

// DefaultInactivityThreshold is the default inactivity threshold as a
// duration.
const DefaultInactivityThreshold = DefaultInactivityThresholdDays * 24 * time.Hour

// InactivityThresholdDays returns the stored inactivity threshold in days. An
// unset threshold uses DefaultInactivityThresholdDays.
func (s *Store) InactivityThresholdDays(ctx context.Context) (int, error) {
	days, err := s.db.Settings().GetInt(ctx, InactivityThresholdKey, DefaultInactivityThresholdDays)
	if err != nil {
		return 0, fmt.Errorf("trust: read inactivity threshold: %w", err)
	}
	if err := validateInactivityThresholdDays(days); err != nil {
		return 0, err
	}
	return int(days), nil
}

// InactivityThreshold returns the inactivity threshold as a duration.
func (s *Store) InactivityThreshold(ctx context.Context) (time.Duration, error) {
	days, err := s.InactivityThresholdDays(ctx)
	if err != nil {
		return 0, err
	}
	return time.Duration(days) * 24 * time.Hour, nil
}

// SetInactivityThresholdDays stores the inactivity threshold in positive whole
// days. A change applies to later admissions; existing restrictions stay.
func (s *Store) SetInactivityThresholdDays(ctx context.Context, days int) error {
	if days < 0 || int64(days) > MaxInactivityThresholdDays {
		return fmt.Errorf("%w: %d days is outside 1..%d", ErrInvalidThreshold, days, MaxInactivityThresholdDays)
	}
	if err := validateInactivityThresholdDays(int64(days)); err != nil {
		return err
	}
	if err := s.db.Settings().SetInt(ctx, InactivityThresholdKey, int64(days)); err != nil {
		return fmt.Errorf("trust: store inactivity threshold: %w", err)
	}
	return nil
}

// validateInactivityThresholdDays checks that days is a positive whole number
// within the duration limit.
func validateInactivityThresholdDays(days int64) error {
	if days <= 0 || days > MaxInactivityThresholdDays {
		return fmt.Errorf("%w: %d days is outside 1..%d", ErrInvalidThreshold, days, MaxInactivityThresholdDays)
	}
	return nil
}

// loadInactivityThresholdDays reads and validates the threshold through the
// settings of the current transaction.
func loadInactivityThresholdDays(ctx context.Context, settings *store.Settings) (int64, error) {
	days, err := settings.GetInt(ctx, InactivityThresholdKey, DefaultInactivityThresholdDays)
	if err != nil {
		return 0, fmt.Errorf("trust: read inactivity threshold: %w", err)
	}
	if err := validateInactivityThresholdDays(days); err != nil {
		return 0, err
	}
	return days, nil
}

// Admit records a confirmed contact with a peer after an authenticated
// handshake. For a Personal peer it compares the prior contact with the
// configured inactivity threshold before recording at and persists a newly
// applicable restriction together with the new contact. An unusable or future
// prior contact restricts the peer. continuous reports a live authenticated
// session that bridged a transport handover, so the time since the stored
// contact is not inactivity. A restriction already stored stays in force.
func (s *Store) Admit(ctx context.Context, id model.DeviceID, at time.Time, continuous bool) (Peer, error) {
	if id.IsZero() {
		return Peer{}, fmt.Errorf("%w: empty device id", ErrInvalidPeer)
	}
	if at.IsZero() {
		return Peer{}, fmt.Errorf("%w: admission without a time", ErrInvalidPeer)
	}

	var admitted Peer
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		peer, err := s.activePeer(ctx, tx, id)
		if err != nil {
			return err
		}

		restricted := peer.Restricted
		if peer.Role == model.RolePersonal {
			days, err := loadInactivityThresholdDays(ctx, store.NewSettings(tx, s.db.Sealer()))
			if err != nil {
				return err
			}
			if !continuous && !restricted {
				restricted = shouldRestrict(peer.LastContactAt, at, time.Duration(days)*24*time.Hour)
			}
		}
		peer.Restricted = restricted
		peer.LastContactAt = at

		const query = "UPDATE peers SET last_contact_at = ?, restricted = ? WHERE device_id = ?"
		if _, err := tx.ExecContext(ctx, query, unixMilli(at), restricted, id.Bytes()); err != nil {
			return fmt.Errorf("trust: admit peer: %w", err)
		}
		admitted = peer
		return nil
	})
	if err != nil {
		return Peer{}, err
	}
	return admitted, nil
}

// shouldRestrict reports whether a contact timestamp has reached the
// threshold or is unusable.
func shouldRestrict(lastContact, at time.Time, threshold time.Duration) bool {
	if lastContact.IsZero() || lastContact.After(at) {
		return true
	}
	return at.Sub(lastContact) >= threshold
}

// CheckpointContact records contact with a live Personal peer without removing
// an existing restriction. The stored contact only moves forward.
func (s *Store) CheckpointContact(ctx context.Context, id model.DeviceID, at time.Time) error {
	if id.IsZero() {
		return fmt.Errorf("%w: empty device id", ErrInvalidPeer)
	}
	if at.IsZero() {
		return fmt.Errorf("%w: contact without a time", ErrInvalidPeer)
	}
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		peer, err := s.activePeer(ctx, tx, id)
		if err != nil {
			return err
		}
		if peer.Role != model.RolePersonal {
			return nil
		}
		if !at.After(peer.LastContactAt) {
			return nil
		}
		if _, err := tx.ExecContext(ctx, "UPDATE peers SET last_contact_at = ? WHERE device_id = ?", unixMilli(at), id.Bytes()); err != nil {
			return fmt.Errorf("trust: checkpoint contact: %w", err)
		}
		return nil
	})
}

// RestoreTrust removes the inactivity restriction of a Personal peer and
// records contact at at. A zero time becomes the current time.
func (s *Store) RestoreTrust(ctx context.Context, id model.DeviceID, at time.Time) (Peer, error) {
	if id.IsZero() {
		return Peer{}, fmt.Errorf("%w: empty device id", ErrInvalidPeer)
	}
	if at.IsZero() {
		at = time.Now()
	}

	var restored Peer
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		peer, err := s.activePeer(ctx, tx, id)
		if err != nil {
			return err
		}
		if peer.Role != model.RolePersonal {
			return fmt.Errorf("%w: inactive device restriction applies to personal peers only", ErrInvalidPeer)
		}
		peer.Restricted = false
		peer.LastContactAt = at

		const query = "UPDATE peers SET last_contact_at = ?, restricted = 0 WHERE device_id = ?"
		if _, err := tx.ExecContext(ctx, query, unixMilli(at), id.Bytes()); err != nil {
			return fmt.Errorf("trust: restore trust: %w", err)
		}
		restored = peer
		return nil
	})
	if err != nil {
		return Peer{}, err
	}
	return restored, nil
}
