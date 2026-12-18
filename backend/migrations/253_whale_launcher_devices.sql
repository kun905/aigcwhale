-- Device grants are created only after interactive, authenticated website consent.
-- id and session_hash are SHA-256 digests of independent 256-bit random secrets.
CREATE TABLE IF NOT EXISTS whale_launcher_devices (
    id VARCHAR(64) PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    api_key_id BIGINT NOT NULL UNIQUE REFERENCES api_keys(id) ON DELETE CASCADE,
    token_version BIGINT NOT NULL,
    session_hash VARCHAR(64) UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    exchange_until TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    last_used_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS whale_launcher_user_idx
    ON whale_launcher_devices(user_id, created_at DESC);
