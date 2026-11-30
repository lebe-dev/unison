ALTER TABLE history_items
ADD COLUMN screenshot INTEGER NOT NULL DEFAULT 0 CHECK (screenshot IN (0, 1));

CREATE INDEX history_items_image_category
ON history_items (kind, screenshot, created_at DESC, seq DESC);
