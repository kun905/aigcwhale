-- Separate per-device billing identity. A missing key with a positive
-- epoch is a tombstone. A status refresh must never recreate deleted keys.
ALTER TABLE whale_launcher_devices
    ADD COLUMN IF NOT EXISTS video_api_key_id BIGINT UNIQUE REFERENCES api_keys(id) ON DELETE SET NULL
        CHECK (video_api_key_id IS NULL OR (video_api_key_id <> api_key_id AND video_api_key_id IS DISTINCT FROM image_api_key_id)),
    ADD COLUMN IF NOT EXISTS video_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS video_epoch BIGINT NOT NULL DEFAULT 0 CHECK (video_epoch >= 0);
