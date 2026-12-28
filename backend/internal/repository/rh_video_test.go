//go:build unit

package repository_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestRHVideoStoreFailureBoundaries(t *testing.T) {
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	store := repository.NewRHVideoStore(db)
	ctx := context.Background()
	const id = "rhv_sample"
	const result = "https://example.test/video.mp4"
	for _, cost := range []float64{-1, 0, math.NaN(), math.Inf(1)} {
		require.ErrorIs(t, store.Succeed(ctx, id, result, cost), service.ErrRHVideoConflict)
	}
	require.ErrorIs(t, store.Succeed(ctx, id, "", 0.24), service.ErrRHVideoConflict)
	require.ErrorIs(t, store.Submitted(ctx, id, "", time.Now()), service.ErrRHVideoConflict)
	m.ExpectBegin()
	m.ExpectQuery("SELECT status FROM rh_video_tasks").WithArgs(id).WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("running"))
	m.ExpectExec("UPDATE rh_video_tasks SET status='succeeded'").WithArgs(id, result, 0.22).WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectExec("UPDATE users").WithArgs(id).WillReturnResult(sqlmock.NewResult(0, 1))
	failed := errors.New("usage log write error")
	m.ExpectExec("INSERT INTO usage_logs").WillReturnError(failed)
	m.ExpectRollback()
	require.ErrorIs(t, store.Succeed(ctx, id, result, 0.22), failed)
	m.ExpectBegin()
	m.ExpectQuery("SELECT status FROM rh_video_tasks").WithArgs(id).WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow("succeeded"))
	m.ExpectRollback()
	require.ErrorIs(t, store.Fail(ctx, id, "old_response"), service.ErrRHVideoConflict)
	require.NoError(t, m.ExpectationsWereMet())
}

// launcherLoopbackDB provisions a fresh local-only database with real migrations.
func TestRHVideoStorePostgres(t *testing.T) {
	db := launcherLoopbackDB(t)
	ctx := context.Background()
	store := repository.NewRHVideoStore(db)
	task := service.RHVideoTask{
		ID: "rhv_A", IdempotencyKey: "a", RequestHash: strings.Repeat("a", 64),
		Model: "video", UpstreamModel: "seedance-2.0-global-mini", Resolution: "720p",
		DurationSeconds: 5, HoldBalance: 2.50, RateMultiplier: 1.5, BalancePerUSD: service.RHVideoBalancePerUSD,
	}
	require.NoError(t, db.QueryRow(`INSERT INTO users(email,password_hash,balance) VALUES ('rh@example.test','fixture',10) RETURNING id`).Scan(&task.UserID))
	require.NoError(t, db.QueryRow(`INSERT INTO groups(name,platform,allow_image_generation,rate_multiplier) VALUES ('video','openai',true,1.5) RETURNING id`).Scan(&task.GroupID))
	require.NoError(t, db.QueryRow(`INSERT INTO api_keys(user_id,group_id,name,key) VALUES ($1,$2,'video','fixture') RETURNING id`, task.UserID, task.GroupID).Scan(&task.APIKeyID))
	require.NoError(t, db.QueryRow(`INSERT INTO accounts(name,platform,type) VALUES ('video','openai','apikey') RETURNING id`).Scan(&task.AccountID))
	_, err := db.Exec(`INSERT INTO account_groups(account_id,group_id) VALUES ($1,$2)`, task.AccountID, task.GroupID)
	require.NoError(t, err)
	wallet := func(available, frozen float64) {
		t.Helper()
		var a, f float64
		require.NoError(t, db.QueryRow(`SELECT balance,frozen_balance FROM users WHERE id=$1`, task.UserID).Scan(&a, &f))
		require.Equal(t, available, a)
		require.Equal(t, frozen, f)
	}

	// Simultaneous replay of the same client request must place just one hold.
	var wg sync.WaitGroup
	type outcome struct {
		t       *service.RHVideoTask
		created bool
		err     error
	}
	var got [8]outcome
	for i := range got {
		wg.Go(func() {
			in := task
			in.ID = fmt.Sprintf("rhv_%d", i)
			got[i].t, got[i].created, got[i].err = store.Reserve(ctx, &in, 1, 1)
		})
	}
	wg.Wait()
	var winners int
	for _, g := range got {
		require.NoError(t, g.err)
		require.Equal(t, got[0].t.ID, g.t.ID)
		if g.created {
			winners++
		}
	}
	require.Equal(t, 1, winners)
	wallet(7.5, 2.5)
	id := got[0].t.ID
	replay, err := store.GetByIdempotencyKey(ctx, task.IdempotencyKey, task.UserID, task.APIKeyID, task.GroupID)
	require.NoError(t, err)
	require.Equal(t, id, replay.ID)
	_, err = store.GetByIdempotencyKey(ctx, task.IdempotencyKey, task.UserID+1, task.APIKeyID, task.GroupID)
	require.ErrorIs(t, err, service.ErrRHVideoNotFound)
	_, err = store.Get(ctx, id, task.UserID, task.APIKeyID+1, task.GroupID)
	require.ErrorIs(t, err, service.ErrRHVideoNotFound)
	_, err = store.Get(ctx, id, task.UserID, task.APIKeyID, task.GroupID+1)
	require.ErrorIs(t, err, service.ErrRHVideoNotFound)
	changed := task
	changed.RequestHash = strings.Repeat("b", 64)
	_, _, err = store.Reserve(ctx, &changed, 1, 1)
	require.ErrorIs(t, err, service.ErrRHVideoConflict)
	task.IdempotencyKey = ""
	_, _, err = store.Reserve(ctx, &task, 1, 3)
	require.ErrorIs(t, err, service.ErrRHVideoLimit)
	_, _, err = store.Reserve(ctx, &task, 3, 1)
	require.ErrorIs(t, err, service.ErrRHVideoLimit)
	past := time.Now().Add(-time.Minute)
	require.NoError(t, store.Submitted(ctx, id, "upstream-a", past))
	claim, err := store.Claim(ctx, 5, time.Minute)
	require.NoError(t, err)
	require.Len(t, claim, 1)
	require.Equal(t, 1, claim[0].PollAttempts)
	claim, err = store.Claim(ctx, 5, time.Minute)
	require.NoError(t, err)
	require.Empty(t, claim)
	require.NoError(t, store.Reschedule(ctx, id, "retry", past))
	claim, err = store.Claim(ctx, 5, time.Minute)
	require.NoError(t, err)
	require.Len(t, claim, 1)
	require.Equal(t, 2, claim[0].PollAttempts)
	const url = "https://example.test/video.mp4"
	// Duplicate workers may race to settle after a slow poll exceeds its lease.
	for i := range got {
		wg.Go(func() { got[i].err = store.Succeed(ctx, id, url, 0.20) })
	}
	wg.Wait()
	for _, g := range got {
		require.NoError(t, g.err)
	}
	wallet(7.90, 0)
	var logs int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM usage_logs WHERE request_id=$1 AND billing_mode='video' AND video_count=1 AND actual_cost=2.10 AND output_cost=1.40 AND total_cost=1.40 AND account_stats_cost=1.40 AND rate_multiplier=1.5`, id).Scan(&logs))
	require.Equal(t, 1, logs)
	require.ErrorIs(t, store.Fail(ctx, id, "late_failure"), service.ErrRHVideoConflict)

	// A higher provider amount uses available funds for the difference.
	_, created, err := store.Reserve(ctx, &task, 1, 1)
	require.NoError(t, err)
	require.True(t, created)
	require.NoError(t, store.Submitted(ctx, task.ID, "upstream-b", past))
	require.NoError(t, store.Succeed(ctx, task.ID, url, 0.4))
	wallet(3.70, 0)
	saved, err := store.Get(ctx, task.ID, task.UserID, task.APIKeyID, task.GroupID)
	require.NoError(t, err)
	require.Equal(t, 0.4, saved.CostUSD)
	require.Equal(t, 7.0, saved.BalancePerUSD)
	require.Equal(t, 2.80, saved.TotalCost)
	require.Equal(t, 4.20, saved.ActualCost)
	task.ID = "rhv_C"
	_, _, err = store.Reserve(ctx, &task, 1, 1)
	require.NoError(t, err)
	require.NoError(t, store.Review(ctx, task.ID, "missing_cost"))
	wallet(1.20, 2.5)
	require.NoError(t, store.Fail(ctx, task.ID, "confirmed_failure"))
	require.NoError(t, store.Fail(ctx, task.ID, "confirmed_failure"))
	wallet(3.70, 0)

	// Simulate a crash between sending the request and receiving the task ID.
	// A stale submission is never automatically retried or refunded.
	task.ID = "rhv_crashed"
	_, _, err = store.Reserve(ctx, &task, 1, 1)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE rh_video_tasks SET created_at=NOW()-INTERVAL '11 minutes' WHERE id=$1`, task.ID)
	require.NoError(t, err)
	claim, err = store.Claim(ctx, 5, time.Minute)
	require.NoError(t, err)
	require.Empty(t, claim)
	saved, err = store.Get(ctx, task.ID, task.UserID, task.APIKeyID, task.GroupID)
	require.NoError(t, err)
	require.Equal(t, "review", saved.Status)
	require.Equal(t, "submission_unconfirmed", saved.ErrorCode)
	wallet(1.20, 2.5)
	require.NoError(t, store.Fail(ctx, task.ID, "reconciled"))

	task.ID = "rhv_overrun"
	_, _, err = store.Reserve(ctx, &task, 1, 1)
	require.NoError(t, err)
	require.NoError(t, store.Submitted(ctx, task.ID, "upstream-overrun", past))
	require.ErrorIs(t, store.Succeed(ctx, task.ID, url, 0.42), service.ErrRHVideoBalance)
	saved, err = store.Get(ctx, task.ID, task.UserID, task.APIKeyID, task.GroupID)
	require.NoError(t, err)
	require.Equal(t, "review", saved.Status)
	require.Equal(t, "insufficient_settlement_balance", saved.ErrorCode)
	require.Equal(t, 0.42, saved.CostUSD)
	require.Equal(t, 2.94, saved.TotalCost)
	require.Zero(t, saved.ActualCost)
	require.Empty(t, saved.VideoURL)
	require.ErrorIs(t, store.Fail(ctx, task.ID, "stale_failure"), service.ErrRHVideoConflict)
	require.ErrorIs(t, store.Succeed(ctx, task.ID, url, 0.01), service.ErrRHVideoConflict)
	wallet(1.20, 2.5)
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM usage_logs WHERE request_id=$1`, task.ID).Scan(&logs))
	require.Zero(t, logs)
	// Expiration erases successful links but preserves receipts and review evidence.
	_, err = db.Exec(`UPDATE rh_video_tasks SET first_success_at=NOW()-INTERVAL '25 hours' WHERE status='succeeded'`)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE rh_video_tasks SET next_poll_at=NOW()-INTERVAL '1 hour',
        first_success_at=NOW()-INTERVAL '23 hours' WHERE id=$1`, task.ID)
	require.NoError(t, err)
	claim, err = store.Claim(ctx, 5, time.Minute)
	require.NoError(t, err)
	require.Empty(t, claim)
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM rh_video_tasks WHERE status='succeeded' AND video_url IS NULL AND actual_cost>0`).Scan(&logs))
	require.Equal(t, 2, logs)
	var preservedURL string
	require.NoError(t, db.QueryRow(`SELECT video_url FROM rh_video_tasks WHERE id=$1`, task.ID).Scan(&preservedURL))
	require.Equal(t, url, preservedURL)
	_, err = db.Exec(`UPDATE users SET balance=balance+1 WHERE id=$1`, task.UserID)
	require.NoError(t, err)
	claim, err = store.Claim(ctx, 5, time.Minute)
	require.NoError(t, err)
	require.Len(t, claim, 1)
	job := claim[0]
	require.Equal(t, "review", job.Status)
	require.Equal(t, "insufficient_settlement_balance", job.ErrorCode)
	require.Equal(t, url, job.VideoURL)
	require.Equal(t, 0.42, job.CostUSD)
	claim, err = store.Claim(ctx, 5, time.Minute)
	require.NoError(t, err)
	require.Empty(t, claim)
	// Funds spent after claiming must prevent a debit and schedule a retry.
	_, err = db.Exec(`UPDATE users SET balance=balance-1 WHERE id=$1`, task.UserID)
	require.NoError(t, err)
	require.ErrorIs(t, store.Succeed(ctx, job.ID, job.VideoURL, job.CostUSD), service.ErrRHVideoBalance)
	_, err = db.Exec(`UPDATE users SET balance=balance+1 WHERE id=$1`, task.UserID)
	require.NoError(t, err)
	claim, err = store.Claim(ctx, 5, time.Minute)
	require.NoError(t, err)
	require.Empty(t, claim)
	_, err = db.Exec(`UPDATE rh_video_tasks SET next_poll_at=NOW()-INTERVAL '1 minute' WHERE id=$1`, task.ID)
	require.NoError(t, err)
	claim, err = store.Claim(ctx, 5, time.Minute)
	require.NoError(t, err)
	require.Len(t, claim, 1)
	require.NoError(t, store.Succeed(ctx, claim[0].ID, claim[0].VideoURL, claim[0].CostUSD))
	wallet(0.29, 0)
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM rh_video_tasks WHERE id=$1 AND
        first_success_at <= NOW()-INTERVAL '23 hours' AND status='succeeded'`, task.ID).Scan(&logs))
	require.Equal(t, 1, logs)
	saved, err = store.Get(ctx, task.ID, task.UserID, task.APIKeyID, task.GroupID)
	require.NoError(t, err)
	require.Equal(t, url, saved.VideoURL)

	// No automatic settlement or delivery after expiry, even for a late leased worker.
	task.ID = "rhv_expired"
	task.HoldBalance = 0.1
	_, _, err = store.Reserve(ctx, &task, 1, 1)
	require.NoError(t, err)
	require.NoError(t, store.Submitted(ctx, task.ID, "upstream-expired", past))
	require.ErrorIs(t, store.Succeed(ctx, task.ID, url, 0.20), service.ErrRHVideoBalance)
	_, err = db.Exec(`UPDATE users SET balance=balance+2 WHERE id=$1`, task.UserID)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE rh_video_tasks SET first_success_at=NOW()-INTERVAL '24 hours',
        next_poll_at=NOW()-INTERVAL '1 minute' WHERE id=$1`, task.ID)
	require.NoError(t, err)
	claim, err = store.Claim(ctx, 5, time.Minute)
	require.NoError(t, err)
	require.Empty(t, claim)
	require.ErrorIs(t, store.Succeed(ctx, task.ID, url, 0.20), service.ErrRHVideoConflict)
	wallet(2.19, 0.1)

	task.ID = "rhv_D"
	task.HoldBalance = 10
	_, _, err = store.Reserve(ctx, &task, 2, 2)
	require.ErrorIs(t, err, service.ErrRHVideoBalance)
	_, err = store.Get(ctx, task.ID, task.UserID, task.APIKeyID, task.GroupID)
	require.ErrorIs(t, err, service.ErrRHVideoNotFound)
	_, err = db.Exec(`UPDATE api_keys SET quota=1 WHERE id=$1`, task.APIKeyID)
	require.NoError(t, err)
	_, _, err = store.Reserve(ctx, &task, 1, 1)
	require.ErrorIs(t, err, service.ErrRHVideoUnsupported)
	wallet(2.19, 0.1)
}

func TestRHVideoBalanceRatePostgres(t *testing.T) {
	db := launcherLoopbackDB(t)
	ctx := context.Background()
	store := repository.NewRHVideoStore(db)
	task := service.RHVideoTask{
		RequestHash: strings.Repeat("b", 64), DurationSeconds: 4, Resolution: "480p",
		BalancePerUSD: service.RHVideoBalancePerUSD, RateMultiplier: 1.5,
	}
	require.NoError(t, db.QueryRow(`INSERT INTO users(email,password_hash,balance) VALUES ('wallet@example.test','fixture',100) RETURNING id`).Scan(&task.UserID))
	require.NoError(t, db.QueryRow(`INSERT INTO groups(name,platform,allow_image_generation,rate_multiplier) VALUES ('wallet','openai',true,1.5) RETURNING id`).Scan(&task.GroupID))
	require.NoError(t, db.QueryRow(`INSERT INTO api_keys(user_id,group_id,name,key) VALUES ($1,$2,'wallet','fixture-wallet') RETURNING id`, task.UserID, task.GroupID).Scan(&task.APIKeyID))
	require.NoError(t, db.QueryRow(`INSERT INTO accounts(name,platform,type) VALUES ('wallet','openai','apikey') RETURNING id`).Scan(&task.AccountID))
	_, err := db.Exec(`INSERT INTO account_groups(account_id,group_id) VALUES ($1,$2)`, task.AccountID, task.GroupID)
	require.NoError(t, err)
	const url = "https://example.test/video.mp4"
	for _, tc := range []struct {
		model, upstream         string
		hold, usd, base, charge float64
	}{
		{"rh-seedance-2.0-mini", "seedance-2.0-global-mini", 2.1, 0.20, 1.40, 2.10},
		{"rh-seedance-2.5", "seedance-2.5-global-token", 21, 0.52, 3.64, 5.46},
		{"rh-seedance-2.6", "seedance-2.6-global-token", 21, 1.532, 10.724, 16.086},
	} {
		task.ID, task.Model, task.UpstreamModel, task.HoldBalance = "rhv_"+tc.model, tc.model, tc.upstream, tc.hold
		if tc.model == "rh-seedance-2.6" {
			task.Resolution = "720p"
		}
		saved, created, err := store.Reserve(ctx, &task, 1, 1)
		require.NoError(t, err)
		require.True(t, created)
		require.Equal(t, 7.0, saved.BalancePerUSD)
		require.NoError(t, store.Submitted(ctx, task.ID, tc.model, time.Now()))
		require.NoError(t, store.Succeed(ctx, task.ID, url, tc.usd))
		require.NoError(t, store.Succeed(ctx, task.ID, url, tc.usd))
		var ok bool
		require.NoError(t, db.QueryRow(`SELECT count(*)=1 FROM rh_video_tasks t JOIN usage_logs l ON l.request_id=t.id
			WHERE t.id=$1 AND t.cost_usd=$2 AND t.total_cost=$3 AND t.actual_cost=$4
			AND l.output_cost=$3 AND l.total_cost=$3 AND l.account_stats_cost=$3 AND l.actual_cost=$4
			AND t.rate_multiplier=1.5 AND l.rate_multiplier=1.5`, task.ID, tc.usd, tc.base, tc.charge).Scan(&ok))
		require.True(t, ok, tc.model)
	}
	// A pre-upgrade submission omitted the conversion column and reserved 0.30.
	_, err = db.Exec(`INSERT INTO rh_video_tasks
		(id,request_hash,user_id,api_key_id,group_id,account_id,model,upstream_model,resolution,duration_seconds,
		hold_usd,rate_multiplier,status,upstream_id,next_poll_at)
		VALUES ('rhv_old','old',$1,$2,$3,$4,'old','old','480p',4,0.30,1.5,'running','legacy',NOW())`,
		task.UserID, task.APIKeyID, task.GroupID, task.AccountID)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE users SET frozen_balance=0.30,balance=balance-0.30 WHERE id=$1`, task.UserID)
	require.NoError(t, err)
	require.NoError(t, store.Succeed(ctx, "rhv_old", url, 0.20))
	legacy, err := store.Get(ctx, "rhv_old", task.UserID, task.APIKeyID, task.GroupID)
	require.NoError(t, err)
	require.Equal(t, 1.0, legacy.BalancePerUSD)
	require.Equal(t, 0.30, legacy.ActualCost)
	var ok bool
	require.NoError(t, db.QueryRow(`SELECT balance=76.054 AND frozen_balance=0 FROM users WHERE id=$1`, task.UserID).Scan(&ok))
	require.True(t, ok)
}
