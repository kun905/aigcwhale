//go:build unit

package repository_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestLauncherImageBindingValidation(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	images := repository.NewAPIKeyRepository(nil, db).(service.LauncherImageRepository)
	marker := fmt.Sprintf("aw-device:image:%064x", 7)
	for _, tc := range []struct {
		name                   string
		keyID                  int64
		epoch                  int64
		key                    string
		enabled, active, valid bool
	}{
		{"legacy", 0, 0, "", false, false, true},
		{"active", 22, 1, marker, true, true, true},
		{"disabled by launcher", 22, 2, marker, false, true, true},
		{"admin disabled", 22, 1, marker, true, false, false},
		{"wrong usage", 22, 1, fmt.Sprintf("aw-device:%064x", 7), true, true, false},
		{"foreign or deleted", 22, 1, "", true, false, false},
		{"tombstone", 0, 2, "", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock.ExpectQuery("SELECT COALESCE").WithArgs(int64(1), int64(11), true).
				WillReturnRows(sqlmock.NewRows([]string{"image_api_key_id", "image_enabled", "image_epoch", "expires_at", "key", "group_id", "active"}).
					AddRow(tc.keyID, tc.enabled, tc.epoch, time.Now().Add(time.Hour), tc.key, 4, tc.active))
			state, err := images.LauncherImageBinding(context.Background(), 1, 11)
			if !tc.valid {
				require.ErrorIs(t, err, service.ErrLauncherDenied)
				require.Zero(t, state)
				return
			}
			require.NoError(t, err)
			require.Equal(t, service.LauncherImageBinding{KeyID: tc.keyID, Epoch: tc.epoch, Enabled: tc.enabled, BillingKey: tc.key}, state)
		})
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestLauncherImageLocalPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	db := launcherLoopbackDB(t)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	repo := repository.NewAPIKeyRepository(client, db)
	devices := repo.(service.LauncherRepository)
	images := repo.(service.LauncherImageRepository)
	var uid, chatGroup, imageGroup int64
	require.NoError(t, db.QueryRow(`INSERT INTO users(email,password_hash) VALUES('image@example.test','test') RETURNING id`).Scan(&uid))
	require.NoError(t, db.QueryRow(`INSERT INTO groups(name,platform) VALUES('chat','openai') RETURNING id`).Scan(&chatGroup))
	require.NoError(t, db.QueryRow(`INSERT INTO groups(name,platform,allow_image_generation) VALUES('image','openai',true) RETURNING id`).Scan(&imageGroup))
	pair := func(n int) int64 {
		expires := time.Now().Add(time.Hour)
		key := &service.APIKey{UserID: uid, Key: fmt.Sprintf("aw-device:%064x", n), Name: "Chat", Status: service.StatusActive, GroupID: &chatGroup, ExpiresAt: &expires}
		grant := service.LauncherGrant{UserID: uid, ID: fmt.Sprintf("%064x", n), ExpiresAt: expires}
		require.NoError(t, devices.CreateLauncherDevice(ctx, key, grant, time.Now().Add(time.Minute)))
		ok, err := devices.ExchangeLauncherDevice(ctx, grant.ID, fmt.Sprintf("%064x", 1000+n))
		require.NoError(t, err)
		require.True(t, ok)
		return key.ID
	}
	candidate := func(n int) *service.APIKey {
		return &service.APIKey{UserID: uid, Key: fmt.Sprintf("aw-device:image:%064x", n), Name: "Image", Status: service.StatusActive, GroupID: &imageGroup}
	}
	a, b := pair(1), pair(2)
	binding, err := images.LauncherImageBinding(ctx, uid, a)
	require.NoError(t, err)
	require.Zero(t, binding)
	_, err = images.SetLauncherImage(ctx, uid, a, candidate(1), 2)
	require.ErrorIs(t, err, service.ErrAPIKeyCountExceeded)
	_, err = images.SetLauncherImage(ctx, uid+1, a, candidate(2), 10)
	require.ErrorIs(t, err, service.ErrLauncherDenied)
	spoof := candidate(3)
	spoof.Key = "ordinary"
	_, err = images.SetLauncherImage(ctx, uid, a, spoof, 10)
	require.ErrorIs(t, err, service.ErrLauncherDenied)

	// Concurrent enable attempts must receive one binding, even at the limit.
	type result struct {
		state service.LauncherImageBinding
		err   error
	}
	const callers = 8
	results := make(chan result, callers)
	start := make(chan struct{})
	for i := range callers {
		go func() {
			<-start
			state, err := images.SetLauncherImage(ctx, uid, a, candidate(10+i), 3)
			results <- result{state, err}
		}()
	}
	close(start)
	for i := range callers {
		res := <-results
		require.NoError(t, res.err)
		if i == 0 {
			binding = res.state
		}
		require.Equal(t, binding, res.state)
	}
	require.NotZero(t, binding.KeyID)
	require.NotEqual(t, a, binding.KeyID)
	require.True(t, binding.Enabled)
	require.Equal(t, int64(1), binding.Epoch)
	grant, err := devices.LauncherGrant(ctx, "", a)
	require.NoError(t, err)
	require.True(t, grant.ImageEnabled)
	count, err := repo.CountByUserID(ctx, uid)
	require.NoError(t, err)
	require.Equal(t, int64(3), count)
	list, err := devices.LauncherDevices(ctx, uid)
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, d := range list {
		require.Equal(t, d.KeyID == a, d.ImageEnabled)
	}
	_, err = db.Exec(`UPDATE api_keys SET quota=4,quota_used=3 WHERE id=$1`, binding.KeyID)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE api_keys SET status='disabled' WHERE id=$1`, a)
	require.NoError(t, err)
	_, err = images.LauncherImageBinding(ctx, uid, a)
	require.ErrorIs(t, err, service.ErrLauncherDenied)
	for range 2 {
		off, err := images.SetLauncherImage(ctx, uid, a, nil, 2)
		require.NoError(t, err)
		require.False(t, off.Enabled)
		require.Equal(t, int64(2), off.Epoch)
	}
	_, err = images.SetLauncherImage(ctx, uid, a, candidate(20), 2)
	require.ErrorIs(t, err, service.ErrLauncherDenied)
	_, err = db.Exec(`UPDATE api_keys SET status='active' WHERE id=$1`, a)
	require.NoError(t, err)
	grant, err = devices.LauncherGrant(ctx, "", a)
	require.NoError(t, err)
	require.False(t, grant.ImageEnabled)
	on, err := images.SetLauncherImage(ctx, uid, a, candidate(20), 2)
	require.NoError(t, err)
	require.Equal(t, int64(3), on.Epoch)
	require.Equal(t, binding.KeyID, on.KeyID)
	require.Equal(t, binding.BillingKey, on.BillingKey)
	chat, err := repo.GetByID(ctx, a)
	require.NoError(t, err)
	require.Equal(t, chatGroup, *chat.GroupID)
	image, err := repo.GetByID(ctx, on.KeyID)
	require.NoError(t, err)
	require.Equal(t, imageGroup, *image.GroupID)
	require.True(t, chat.ExpiresAt.Equal(*image.ExpiresAt))
	require.Equal(t, float64(4), image.Quota)
	require.Equal(t, float64(3), image.QuotaUsed)
	require.ErrorIs(t, devices.RevokeLauncherDevice(ctx, uid+1, a), service.ErrLauncherDenied)
	require.NoError(t, devices.RevokeLauncherDevice(ctx, uid, a))
	for _, id := range []int64{a, on.KeyID} {
		key, err := repo.GetByID(ctx, id)
		require.NoError(t, err)
		require.False(t, key.IsActive())
	}
	_, err = images.LauncherImageBinding(ctx, uid, a)
	require.ErrorIs(t, err, service.ErrLauncherDenied)
	_, err = images.SetLauncherImage(ctx, uid, a, candidate(21), 10)
	require.ErrorIs(t, err, service.ErrLauncherDenied)

	t.Run("another_device_cannot_exceed_the_key_limit", func(t *testing.T) {
		first, second := pair(3), pair(4)
		before, err := repo.CountByUserID(ctx, uid)
		require.NoError(t, err)
		wait := make(chan struct{})
		outcomes := make(chan error, 2)
		for _, id := range []int64{first, second} {
			go func() {
				<-wait
				_, err := images.SetLauncherImage(ctx, uid, id, candidate(100+int(id)), int(before+1))
				outcomes <- err
			}()
		}
		close(wait)
		winners := 0
		for range 2 {
			if err := <-outcomes; err != nil {
				require.ErrorIs(t, err, service.ErrAPIKeyCountExceeded)
			} else {
				winners++
			}
		}
		require.Equal(t, 1, winners)
	})
	t.Run("revoke_serializes_with_first_enable", func(t *testing.T) {
		id := pair(5)
		wait := make(chan struct{})
		outcome := make(chan error, 1)
		go func() {
			<-wait
			_, err := images.SetLauncherImage(ctx, uid, id, candidate(40), 0)
			outcome <- err
		}()
		close(wait)
		require.NoError(t, devices.RevokeLauncherDevice(ctx, uid, id))
		if err := <-outcome; err != nil {
			require.ErrorIs(t, err, service.ErrLauncherDenied)
		}
		var active int
		require.NoError(t, db.QueryRow(`SELECT count(*) FROM api_keys
			WHERE (id=$1 OR key=$2) AND status='active'`, id, candidate(40).Key).Scan(&active))
		require.Zero(t, active)
	})

	// A manually disabled, expired or removed key can never be reissued via a toggle.
	second, err := images.SetLauncherImage(ctx, uid, b, candidate(30), 10)
	require.NoError(t, err)
	require.NotEqual(t, second.KeyID, on.KeyID)
	_, err = db.Exec(`UPDATE api_keys SET status='quota_exhausted' WHERE id=$1`, second.KeyID)
	require.NoError(t, err)
	poll, err := images.LauncherImageBinding(ctx, uid, b)
	require.NoError(t, err)
	require.Equal(t, second, poll)
	for _, query := range []string{
		`UPDATE api_keys SET status='inactive' WHERE id=$1`,
		`UPDATE api_keys SET status='active',expires_at=now()-interval '1 hour' WHERE id=$1`,
		`UPDATE api_keys SET expires_at=now()+interval '1 hour',deleted_at=now() WHERE id=$1`,
		`DELETE FROM api_keys WHERE id=$1`,
	} {
		_, err = db.Exec(query, second.KeyID)
		require.NoError(t, err)
		_, err = images.LauncherImageBinding(ctx, uid, b)
		require.ErrorIs(t, err, service.ErrLauncherDenied)
		_, err = images.SetLauncherImage(ctx, uid, b, candidate(31), 10)
		require.ErrorIs(t, err, service.ErrLauncherDenied)
	}
}
