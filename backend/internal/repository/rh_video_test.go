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
		DurationSeconds: 5, HoldUSD: 2.50, RateMultiplier: 1.5,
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
		wg.Go(func() { got[i].err = store.Succeed(ctx, id, url, 0.22) })
	}
	wg.Wait()
	for _, g := range got {
		require.NoError(t, g.err)
	}
	wallet(9.67, 0)
	var logs int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM usage_logs WHERE request_id=$1 AND billing_mode='video' AND video_count=1 AND actual_cost=0.33 AND account_stats_cost=0.22 AND rate_multiplier=1.5`, id).Scan(&logs))
	require.Equal(t, 1, logs)
	require.ErrorIs(t, store.Fail(ctx, id, "late_failure"), service.ErrRHVideoConflict)

	// A higher provider amount uses available funds for the difference.
	_, created, err := store.Reserve(ctx, &task, 1, 1)
	require.NoError(t, err)
	require.True(t, created)
	require.NoError(t, store.Submitted(ctx, task.ID, "upstream-b", past))
	require.NoError(t, store.Succeed(ctx, task.ID, url, 3))
	wallet(5.17, 0)
	saved, err := store.Get(ctx, task.ID, task.UserID, task.APIKeyID, task.GroupID)
	require.NoError(t, err)
	require.Equal(t, 3.0, saved.CostUSD)
	require.Equal(t, 4.50, saved.ActualCost)
	task.ID = "rhv_C"
	_, _, err = store.Reserve(ctx, &task, 1, 1)
	require.NoError(t, err)
	require.NoError(t, store.Review(ctx, task.ID, "missing_cost"))
	wallet(2.67, 2.5)
	require.NoError(t, store.Fail(ctx, task.ID, "confirmed_failure"))
	require.NoError(t, store.Fail(ctx, task.ID, "confirmed_failure"))
	wallet(5.17, 0)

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
	wallet(2.67, 2.5)
	require.NoError(t, store.Fail(ctx, task.ID, "reconciled"))

	task.ID = "rhv_overrun"
	_, _, err = store.Reserve(ctx, &task, 1, 1)
	require.NoError(t, err)
	require.NoError(t, store.Submitted(ctx, task.ID, "upstream-overrun", past))
	require.ErrorIs(t, store.Succeed(ctx, task.ID, url, 4), service.ErrRHVideoBalance)
	saved, err = store.Get(ctx, task.ID, task.UserID, task.APIKeyID, task.GroupID)
	require.NoError(t, err)
	require.Equal(t, "review", saved.Status)
	require.Equal(t, "insufficient_settlement_balance", saved.ErrorCode)
	require.Equal(t, 4.0, saved.CostUSD)
	require.Zero(t, saved.ActualCost)
	require.Empty(t, saved.VideoURL)
	require.ErrorIs(t, store.Fail(ctx, task.ID, "stale_failure"), service.ErrRHVideoConflict)
	require.ErrorIs(t, store.Succeed(ctx, task.ID, url, 0.01), service.ErrRHVideoConflict)
	wallet(2.67, 2.5)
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
	require.Equal(t, 4.0, job.CostUSD)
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
	wallet(0.17, 0)
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM rh_video_tasks WHERE id=$1 AND
        first_success_at <= NOW()-INTERVAL '23 hours' AND status='succeeded'`, task.ID).Scan(&logs))
	require.Equal(t, 1, logs)
	saved, err = store.Get(ctx, task.ID, task.UserID, task.APIKeyID, task.GroupID)
	require.NoError(t, err)
	require.Equal(t, url, saved.VideoURL)

	// No automatic settlement or delivery after expiry, even for a late leased worker.
	task.ID = "rhv_expired"
	task.HoldUSD = 0.1
	_, _, err = store.Reserve(ctx, &task, 1, 1)
	require.NoError(t, err)
	require.NoError(t, store.Submitted(ctx, task.ID, "upstream-expired", past))
	require.ErrorIs(t, store.Succeed(ctx, task.ID, url, 1), service.ErrRHVideoBalance)
	_, err = db.Exec(`UPDATE users SET balance=balance+2 WHERE id=$1`, task.UserID)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE rh_video_tasks SET first_success_at=NOW()-INTERVAL '24 hours',
        next_poll_at=NOW()-INTERVAL '1 minute' WHERE id=$1`, task.ID)
	require.NoError(t, err)
	claim, err = store.Claim(ctx, 5, time.Minute)
	require.NoError(t, err)
	require.Empty(t, claim)
	require.ErrorIs(t, store.Succeed(ctx, task.ID, url, 1), service.ErrRHVideoConflict)
	wallet(2.07, 0.1)

	task.ID = "rhv_D"
	task.HoldUSD = 10
	_, _, err = store.Reserve(ctx, &task, 2, 2)
	require.ErrorIs(t, err, service.ErrRHVideoBalance)
	_, err = store.Get(ctx, task.ID, task.UserID, task.APIKeyID, task.GroupID)
	require.ErrorIs(t, err, service.ErrRHVideoNotFound)
	_, err = db.Exec(`UPDATE api_keys SET quota=1 WHERE id=$1`, task.APIKeyID)
	require.NoError(t, err)
	_, _, err = store.Reserve(ctx, &task, 1, 1)
	require.ErrorIs(t, err, service.ErrRHVideoUnsupported)
	wallet(2.07, 0.1)
}
