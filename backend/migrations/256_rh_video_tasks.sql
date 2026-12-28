-- RunningHub tasks outlive a request, Redis leases and API key changes.
-- Retain the original billing identifiers even after a group is reassigned.
CREATE TABLE IF NOT EXISTS rh_video_tasks (
    id VARCHAR(64) PRIMARY KEY,
    user_id BIGINT NOT NULL,
    api_key_id BIGINT NOT NULL,
    group_id BIGINT NOT NULL,
    account_id BIGINT NOT NULL,
    idempotency_key VARCHAR(256),
    request_hash VARCHAR(64) NOT NULL,
    model VARCHAR(100) NOT NULL,
    upstream_model VARCHAR(100) NOT NULL,
    resolution VARCHAR(10) NOT NULL,
    duration_seconds INTEGER NOT NULL,
    hold_usd NUMERIC(20,8) NOT NULL CHECK (hold_usd > 0),
    rate_multiplier NUMERIC(10,4) NOT NULL CHECK (rate_multiplier > 0),
    cost_usd NUMERIC(20,10) CHECK (cost_usd >= 0),
    total_cost NUMERIC(20,10) NOT NULL DEFAULT 0 CHECK (total_cost >= 0),
    actual_cost NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (actual_cost >= 0),
    status VARCHAR(16) NOT NULL DEFAULT 'submitting'
        CHECK (status IN ('submitting','running','review','succeeded','failed')),
    upstream_id VARCHAR(256),
    video_url TEXT,
    error_code VARCHAR(128),
    poll_attempts INTEGER NOT NULL DEFAULT 0,
    next_poll_at TIMESTAMPTZ,
    first_success_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CHECK (status <> 'running' OR (upstream_id IS NOT NULL AND next_poll_at IS NOT NULL)),
    CHECK (status <> 'succeeded' OR (cost_usd IS NOT NULL AND first_success_at IS NOT NULL)),
    CHECK (status = 'succeeded' OR actual_cost = 0)
);

CREATE UNIQUE INDEX IF NOT EXISTS rh_video_request_unique ON rh_video_tasks(api_key_id,idempotency_key)
    WHERE idempotency_key IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS rh_video_upstream_unique ON rh_video_tasks(account_id,upstream_id)
    WHERE upstream_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS rh_video_due ON rh_video_tasks(next_poll_at,id) WHERE status = 'running';
CREATE INDEX IF NOT EXISTS rh_video_submitting ON rh_video_tasks(created_at) WHERE status = 'submitting';
CREATE INDEX IF NOT EXISTS rh_video_review_due ON rh_video_tasks(next_poll_at,id)
    WHERE status='review' AND error_code='insufficient_settlement_balance';
CREATE INDEX IF NOT EXISTS rh_video_expirable ON rh_video_tasks(first_success_at)
    WHERE status='succeeded' AND video_url IS NOT NULL;
CREATE INDEX IF NOT EXISTS rh_video_user_active ON rh_video_tasks(user_id)
    WHERE status IN ('submitting','running','review');
CREATE INDEX IF NOT EXISTS rh_video_account_active ON rh_video_tasks(account_id)
    WHERE status IN ('submitting','running','review');
