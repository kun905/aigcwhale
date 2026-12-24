-- A device owns at most one separate image billing identity. Existing devices
-- remain off. A positive epoch with a removed key is a tombstone, never a new
-- grant: an administrative deletion must not recreate a key on the next login.
ALTER TABLE whale_launcher_devices
    ADD COLUMN IF NOT EXISTS image_api_key_id BIGINT UNIQUE REFERENCES api_keys(id) ON DELETE SET NULL
        CHECK (image_api_key_id <> api_key_id),
    ADD COLUMN IF NOT EXISTS image_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS image_epoch BIGINT NOT NULL DEFAULT 0 CHECK (image_epoch >= 0);
