package repository

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

type rhVideoStore struct{ db *sql.DB }

func NewRHVideoStore(db *sql.DB) service.RHVideoStore {
	return &rhVideoStore{db: db}
}

const rhTaskPrefix = `
    t.id, COALESCE(t.idempotency_key,''), t.request_hash,
    t.user_id,t.api_key_id,t.group_id,t.account_id,
    t.model,t.upstream_model,t.resolution,t.duration_seconds,
    t.hold_usd,t.rate_multiplier,t.balance_per_usd,t.total_cost,t.actual_cost,COALESCE(t.cost_usd,0),
    t.status,COALESCE(t.upstream_id,''),`
const rhTaskSuffix = `,COALESCE(t.error_code,''),t.poll_attempts,t.created_at,t.updated_at`
const rhTaskColumns = rhTaskPrefix + `
    CASE WHEN t.status='succeeded' AND t.first_success_at>NOW()-INTERVAL '24 hours'
        THEN COALESCE(t.video_url,'') ELSE '' END` + rhTaskSuffix

// Only a leased worker may obtain the vendor URL before payment.
const rhWorkerColumns = rhTaskPrefix + `COALESCE(t.video_url,'')` + rhTaskSuffix

func scanRHVideo(row interface{ Scan(...any) error }) (*service.RHVideoTask, error) {
	var t service.RHVideoTask
	err := row.Scan(&t.ID, &t.IdempotencyKey, &t.RequestHash,
		&t.UserID, &t.APIKeyID, &t.GroupID, &t.AccountID,
		&t.Model, &t.UpstreamModel, &t.Resolution, &t.DurationSeconds,
		&t.HoldBalance, &t.RateMultiplier, &t.BalancePerUSD, &t.TotalCost, &t.ActualCost, &t.CostUSD,
		&t.Status, &t.UpstreamID, &t.VideoURL, &t.ErrorCode,
		&t.PollAttempts, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrRHVideoNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *rhVideoStore) Get(ctx context.Context, id string, userID, apiKeyID, groupID int64) (*service.RHVideoTask, error) {
	return scanRHVideo(s.db.QueryRowContext(ctx, `SELECT `+rhTaskColumns+`
        FROM rh_video_tasks t WHERE t.id=$1 AND t.user_id=$2 AND t.api_key_id=$3 AND t.group_id=$4`,
		id, userID, apiKeyID, groupID))
}

func (s *rhVideoStore) GetByIdempotencyKey(ctx context.Context, idemKey string, userID, apiKeyID, groupID int64) (*service.RHVideoTask, error) {
	if idemKey == "" {
		return nil, service.ErrRHVideoNotFound
	}
	return scanRHVideo(s.db.QueryRowContext(ctx, `SELECT `+rhTaskColumns+`
        FROM rh_video_tasks t WHERE t.idempotency_key=$1 AND t.user_id=$2 AND t.api_key_id=$3 AND t.group_id=$4`,
		idemKey, userID, apiKeyID, groupID))
}

// Serialize admission by user and then by account. Counts must run in a separate
// READ COMMITTED statement after the locks, so waiters see committed contenders.
// Holds are persisted with the task before the first upstream request.
func (s *rhVideoStore) Reserve(ctx context.Context, t *service.RHVideoTask, userLimit, accountLimit int) (*service.RHVideoTask, bool, error) {
	if t == nil || !strings.HasPrefix(t.ID, "rhv_") || t.RequestHash == "" ||
		t.BalancePerUSD != service.RHVideoBalancePerUSD || !validRHAmount(t.HoldBalance) || t.HoldBalance <= 0 ||
		!validRHAmount(t.RateMultiplier) || t.RateMultiplier <= 0 {
		return nil, false, service.ErrRHVideoUnsupported
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	// Serialize admission with opt-out and device revocation. Once admitted
	// the existing task worker must still finish, even after revocation.
	if t.LauncherDeviceID != 0 {
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT TRUE FROM whale_launcher_devices d
            JOIN api_keys p ON p.id=d.api_key_id AND p.user_id=d.user_id
            WHERE d.user_id=$1 AND d.api_key_id=$2 AND d.video_api_key_id=$3
            AND d.video_enabled AND d.video_epoch=$4 AND d.revoked_at IS NULL
            AND d.session_hash IS NOT NULL AND d.expires_at>NOW()
            AND p.deleted_at IS NULL AND p.status IN ('active','quota_exhausted')
            AND (p.expires_at IS NULL OR p.expires_at>NOW()) FOR SHARE OF d,p`,
			t.UserID, t.LauncherDeviceID, t.APIKeyID, t.LauncherEpoch).Scan(&ok); err != nil {
			return nil, false, rhEligibilityError(err)
		}
	}
	var userMax, accountMax int
	err = tx.QueryRowContext(ctx, `SELECT concurrency FROM users
        WHERE id=$1 AND deleted_at IS NULL AND status='active' FOR NO KEY UPDATE`, t.UserID).Scan(&userMax)
	if err != nil {
		return nil, false, rhEligibilityError(err)
	}
	if t.IdempotencyKey != "" {
		existing, readErr := scanRHVideo(tx.QueryRowContext(ctx, `SELECT `+rhTaskColumns+` FROM rh_video_tasks t
            WHERE t.api_key_id=$1 AND t.idempotency_key=$2`, t.APIKeyID, t.IdempotencyKey))
		if readErr == nil {
			if existing.UserID != t.UserID || existing.GroupID != t.GroupID || existing.RequestHash != t.RequestHash {
				return nil, false, service.ErrRHVideoConflict
			}
			return existing, false, nil
		}
		if !errors.Is(readErr, service.ErrRHVideoNotFound) {
			return nil, false, readErr
		}
	}
	// A video cannot bypass an unsupported quota by allowing a potentially
	// long-running request to outlive the key's billing window.
	err = tx.QueryRowContext(ctx, `SELECT a.concurrency FROM accounts a
        JOIN account_groups ag ON ag.account_id=a.id
        JOIN groups g ON g.id=ag.group_id
        JOIN api_keys k ON k.group_id=g.id
        WHERE k.id=$1 AND k.user_id=$2 AND g.id=$3 AND a.id=$4
        AND k.deleted_at IS NULL AND k.status='active' AND (k.expires_at IS NULL OR k.expires_at>NOW())
        AND k.quota=0 AND k.rate_limit_5h=0 AND k.rate_limit_1d=0 AND k.rate_limit_7d=0
        AND g.deleted_at IS NULL AND g.status='active' AND g.subscription_type='standard'
        AND g.platform='openai' AND g.allow_image_generation AND g.rate_multiplier=$5
        AND a.deleted_at IS NULL AND a.status='active' AND a.schedulable
        AND a.type='apikey' AND a.platform='openai'
        AND COALESCE((a.extra->>'quota_limit')::numeric,0)=0
        AND COALESCE((a.extra->>'quota_daily_limit')::numeric,0)=0
        AND COALESCE((a.extra->>'quota_weekly_limit')::numeric,0)=0
        AND NOT EXISTS (SELECT 1 FROM user_platform_quotas q
            WHERE q.user_id=k.user_id AND q.platform='openai' AND q.deleted_at IS NULL
            AND (q.daily_limit_usd IS NOT NULL OR q.weekly_limit_usd IS NOT NULL OR q.monthly_limit_usd IS NOT NULL))
        FOR NO KEY UPDATE OF a FOR SHARE OF k,g,ag`, t.APIKeyID, t.UserID, t.GroupID, t.AccountID, t.RateMultiplier).Scan(&accountMax)
	if err != nil {
		return nil, false, rhEligibilityError(err)
	}
	var userCount, accountCount int
	err = tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE user_id=$1),count(*) FILTER (WHERE account_id=$2)
        FROM rh_video_tasks WHERE status IN ('submitting','running','review') AND (user_id=$1 OR account_id=$2)`,
		t.UserID, t.AccountID).Scan(&userCount, &accountCount)
	if err != nil {
		return nil, false, err
	}
	if userCount >= min(userMax, userLimit) || accountCount >= min(accountMax, accountLimit) {
		return nil, false, service.ErrRHVideoLimit
	}
	saved, err := scanRHVideo(tx.QueryRowContext(ctx, `
        INSERT INTO rh_video_tasks AS t
        (id,idempotency_key,request_hash,user_id,api_key_id,group_id,account_id,
         model,upstream_model,resolution,duration_seconds,hold_usd,rate_multiplier,balance_per_usd)
        VALUES ($1,NULLIF($2,''),$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
        RETURNING `+rhTaskColumns, t.ID, t.IdempotencyKey, t.RequestHash, t.UserID, t.APIKeyID, t.GroupID, t.AccountID,
		t.Model, t.UpstreamModel, t.Resolution, t.DurationSeconds, t.HoldBalance, t.RateMultiplier, t.BalancePerUSD))
	if err != nil {
		return nil, false, err
	}
	// Calculate from the stored decimal, so release and capture always reverse
	// exactly the same amount even if the input required rounding.
	res, err := tx.ExecContext(ctx, `UPDATE users u SET balance=u.balance-t.hold_usd,
        frozen_balance=u.frozen_balance+t.hold_usd, updated_at=NOW()
        FROM rh_video_tasks t WHERE t.id=$1 AND u.id=t.user_id AND u.balance>=t.hold_usd`, saved.ID)
	if err = rhRequireUpdate(res, err, service.ErrRHVideoBalance); err != nil {
		return nil, false, err
	}
	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	return saved, true, nil
}

func rhEligibilityError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrRHVideoUnsupported
	}
	return err
}

func rhRequireUpdate(res sql.Result, err, missing error) error {
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return missing
	}
	return nil
}

func validRHAmount(n float64) bool { return n >= 0 && !math.IsInf(n, 0) && !math.IsNaN(n) }

func (s *rhVideoStore) Submitted(ctx context.Context, id, upstreamID string, next time.Time) error {
	if strings.TrimSpace(upstreamID) == "" {
		return service.ErrRHVideoConflict
	}
	res, err := s.db.ExecContext(ctx, `UPDATE rh_video_tasks SET status='running',upstream_id=$2,
        next_poll_at=$3,updated_at=NOW() WHERE id=$1 AND status='submitting'`, id, upstreamID, next)
	return rhRequireUpdate(res, err, service.ErrRHVideoConflict)
}

func (s *rhVideoStore) Claim(ctx context.Context, limit int, lease time.Duration) ([]*service.RHVideoTask, error) {
	if limit < 1 || lease < time.Millisecond {
		return nil, service.ErrRHVideoLimit
	}
	// If a worker died during submission the vendor might have accepted it.
	// Keep the hold and flag for reconciliation; never resubmit or auto-refund.
	rows, err := s.db.QueryContext(ctx, `WITH abandoned AS (
        UPDATE rh_video_tasks SET status='review',error_code='submission_unconfirmed',updated_at=NOW()
        WHERE status='submitting' AND created_at < NOW()-INTERVAL '10 minutes'
    ), expired AS (
        UPDATE rh_video_tasks SET video_url=NULL WHERE id IN (
            SELECT id FROM rh_video_tasks WHERE status='succeeded' AND video_url IS NOT NULL
            AND first_success_at<=NOW()-INTERVAL '24 hours'
            ORDER BY first_success_at LIMIT 256 FOR UPDATE SKIP LOCKED
        )
    ), due AS (
        SELECT v.id FROM rh_video_tasks v WHERE v.next_poll_at<=NOW() AND (
            v.status='running' OR (
                v.status='review' AND v.error_code='insufficient_settlement_balance'
                AND v.first_success_at>NOW()-INTERVAL '24 hours'
                AND v.video_url IS NOT NULL AND v.cost_usd IS NOT NULL
                AND EXISTS (SELECT 1 FROM users u WHERE u.id=v.user_id
                    AND u.frozen_balance>=v.hold_usd
                    AND u.balance>=ROUND(v.total_cost*v.rate_multiplier,8)-v.hold_usd)
            )
        )
        ORDER BY v.next_poll_at,v.id LIMIT $1 FOR UPDATE OF v SKIP LOCKED
    ) UPDATE rh_video_tasks AS t SET next_poll_at=NOW()+($2::bigint*INTERVAL '1 millisecond'),
        poll_attempts=t.poll_attempts+1,updated_at=NOW()
        FROM due WHERE t.id=due.id RETURNING `+rhWorkerColumns, limit, lease.Milliseconds())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var tasks []*service.RHVideoTask
	for rows.Next() {
		t, err := scanRHVideo(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

func (s *rhVideoStore) Reschedule(ctx context.Context, id, code string, next time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE rh_video_tasks SET next_poll_at=$3,error_code=NULLIF($2,''),
        first_success_at=CASE WHEN $2='missing_cost' THEN COALESCE(first_success_at,NOW()) ELSE first_success_at END,
        updated_at=NOW() WHERE id=$1 AND status='running'`, id, code, next)
	return rhRequireUpdate(res, err, service.ErrRHVideoConflict)
}

func (s *rhVideoStore) Review(ctx context.Context, id, code string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE rh_video_tasks SET next_poll_at=NULL,error_code=$2,
        status='review',updated_at=NOW() WHERE id=$1 AND cost_usd IS NULL AND status IN ('submitting','running','review')`, id, code)
	return rhRequireUpdate(res, err, service.ErrRHVideoConflict)
}
