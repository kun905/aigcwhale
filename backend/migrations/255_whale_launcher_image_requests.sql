-- The image key belongs to one paired launcher device. Do not expire a claim
-- with its Redis result: a delayed retry must never trigger another purchase.
CREATE TABLE IF NOT EXISTS whale_launcher_image_requests (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    api_key_id BIGINT NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
    request_id UUID NOT NULL,
    request_digest CHAR(64) NOT NULL,
    task_id VARCHAR(40) NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (user_id, api_key_id, request_id)
);
