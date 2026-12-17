-- Last confirmed contact and the local inactivity restriction of a peer.
-- Existing peers start from the last time they were seen; the threshold stays
-- unset so the default applies.
ALTER TABLE peers ADD COLUMN last_contact_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE peers ADD COLUMN restricted INTEGER NOT NULL DEFAULT 0 CHECK (restricted IN (0, 1));
UPDATE peers SET last_contact_at = last_seen_at;
