package repository

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (s *rhVideoStore) Succeed(ctx context.Context, id, videoURL string, costUSD float64) error {
	if !validRHAmount(costUSD) || costUSD == 0 || strings.TrimSpace(videoURL) == "" {
		return service.ErrRHVideoConflict
	}
	return s.finish(ctx, id, true, videoURL, "", costUSD)
}

func (s *rhVideoStore) Fail(ctx context.Context, id, code string) error {
	return s.finish(ctx, id, false, "", code, 0)
}

// The video row is the durable one-shot receipt. Transition it, release its
// specific hold and write the usage log together, or roll back all three.
// All arithmetic uses PostgreSQL NUMERIC, with one rounding to wallet precision.
func (s *rhVideoStore) finish(ctx context.Context, id string, success bool, videoURL, code string, costUSD float64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var state string
	err = tx.QueryRowContext(ctx, `SELECT status FROM rh_video_tasks WHERE id=$1 FOR UPDATE`, id).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrRHVideoNotFound
	}
	if err != nil {
		return err
	}
	if state == "failed" || state == "succeeded" {
		if (state == "succeeded") == success {
			return nil
		}
		return service.ErrRHVideoConflict
	}
	if success {
		if state != "running" && state != "review" {
			return service.ErrRHVideoConflict
		}
		res, updateErr := tx.ExecContext(ctx, `UPDATE rh_video_tasks SET status='succeeded',video_url=$2,
            error_code=NULL, cost_usd=$3::numeric(20,10),
            total_cost=$3::numeric(20,10)*balance_per_usd,
            actual_cost=round($3::numeric(20,10)*balance_per_usd*rate_multiplier,8),
            first_success_at=COALESCE(first_success_at,NOW()),
            next_poll_at=NULL,updated_at=NOW() WHERE id=$1
            AND (first_success_at IS NULL OR first_success_at>clock_timestamp()-INTERVAL '24 hours')
            AND (cost_usd IS NULL OR (cost_usd=$3::numeric(20,10) AND video_url=$2))`, id, videoURL, costUSD)
		err = rhRequireUpdate(res, updateErr, service.ErrRHVideoConflict)
	} else {
		// A paid, completed result awaiting funds cannot be released by a
		// late failure response from another poller.
		res, updateErr := tx.ExecContext(ctx, `UPDATE rh_video_tasks SET status='failed',error_code=$2,
            next_poll_at=NULL,updated_at=NOW() WHERE id=$1 AND cost_usd IS NULL`, id, code)
		err = rhRequireUpdate(res, updateErr, service.ErrRHVideoConflict)
	}
	if err != nil {
		return err
	}
	// A disabled or soft-deleted user may still have outstanding holds.
	res, err := tx.ExecContext(ctx, `UPDATE users u SET balance=u.balance+t.hold_usd-t.actual_cost,
        frozen_balance=u.frozen_balance-t.hold_usd,updated_at=NOW()
        FROM rh_video_tasks t WHERE t.id=$1 AND u.id=t.user_id AND u.frozen_balance>=t.hold_usd
        AND (t.actual_cost<=t.hold_usd OR u.balance>=t.actual_cost-t.hold_usd)`, id)
	if err = rhRequireUpdate(res, err, service.ErrRHVideoBalance); err != nil {
		if success && errors.Is(err, service.ErrRHVideoBalance) {
			// Retain both the provider evidence and the entire hold. No usage
			// row or URL is exposed until a later reconciliation succeeds.
			_, err = tx.ExecContext(ctx, `UPDATE rh_video_tasks SET status='review',
                actual_cost=0,error_code='insufficient_settlement_balance',
                next_poll_at=clock_timestamp()+INTERVAL '30 seconds' WHERE id=$1`, id)
			if err != nil {
				return err
			}
			if err = tx.Commit(); err != nil {
				return err
			}
			return service.ErrRHVideoBalance
		}
		return err
	}
	if success {
		// Usage and account stats use wallet units. Preserve the original
		// vendor amount only on the task, and apply no account markup.
		res, err = tx.ExecContext(ctx, `INSERT INTO usage_logs
            (request_id,user_id,api_key_id,account_id,group_id,model,requested_model,upstream_model,
             video_count,video_resolution,video_duration_seconds,billing_mode,billing_type,request_type,
             output_cost,total_cost,actual_cost,rate_multiplier,account_stats_cost,account_rate_multiplier,
             duration_ms,created_at)
            SELECT id,user_id,api_key_id,account_id,group_id,model,model,upstream_model,
                1,resolution,duration_seconds,'video',$2,$3,
                total_cost,total_cost,actual_cost,rate_multiplier,total_cost,1,
                LEAST(2147483647,GREATEST(0,EXTRACT(EPOCH FROM (first_success_at-created_at))*1000))::integer,NOW()
            FROM rh_video_tasks WHERE id=$1 AND first_success_at>clock_timestamp()-INTERVAL '24 hours'`,
			id, service.BillingTypeBalance, service.RequestTypeSync)
		if err = rhRequireUpdate(res, err, service.ErrRHVideoConflict); err != nil {
			return err
		}
	}
	return tx.Commit()
}
