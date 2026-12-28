-- Pre-migration tasks reserved and settled one balance unit per USD.
-- New submissions explicitly snapshot the site's fixed conversion rate.
ALTER TABLE rh_video_tasks
    ADD COLUMN IF NOT EXISTS balance_per_usd NUMERIC(12,6) NOT NULL DEFAULT 1
    CHECK (balance_per_usd > 0);

COMMENT ON COLUMN rh_video_tasks.hold_usd IS 'Reserved wallet units (legacy column name), including conversion and group multiplier';
COMMENT ON COLUMN rh_video_tasks.cost_usd IS 'Actual provider cost in USD, before conversion and group multiplier';
COMMENT ON COLUMN rh_video_tasks.balance_per_usd IS 'Wallet units per provider USD at submission';
