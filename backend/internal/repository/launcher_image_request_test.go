//go:build unit

package repository_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestLauncherImageRequestPostgres(t *testing.T) {
	db := launcherLoopbackDB(t)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	repo := repository.NewAPIKeyRepository(client, db).(service.LauncherImageRequestStore)
	ctx := context.Background()
	owner := service.ImageTaskOwner{}
	require.NoError(t, db.QueryRow(`INSERT INTO users(email,password_hash) VALUES ('m71@example.test','fixture') RETURNING id`).Scan(&owner.UserID))
	require.NoError(t, db.QueryRow(`INSERT INTO api_keys(user_id,key,name) VALUES ($1,'aw-device:image:fixture','fixture') RETURNING id`, owner.UserID).Scan(&owner.APIKeyID))
	req := service.LauncherImageRequest{ID: uuid.NewString(), Digest: strings.Repeat("c", 64)}
	storageFailure := errors.New("initial task cache unavailable")
	_, claimed, err := repo.ClaimLauncherImageRequest(ctx, owner, req, "imgtask_failed", func() error { return storageFailure })
	require.ErrorIs(t, err, storageFailure)
	require.False(t, claimed)
	_, _, err = repo.LookupLauncherImageRequest(ctx, owner, req.ID)
	require.ErrorIs(t, err, service.ErrImageTaskNotFound)

	var saves atomic.Int64
	save := func() error { saves.Add(1); return nil }
	type outcome struct {
		id      string
		claimed bool
		err     error
	}
	var got [12]outcome
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range got {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			got[i].id, got[i].claimed, got[i].err = repo.ClaimLauncherImageRequest(ctx, owner, req, fmt.Sprintf("imgtask_%032x", i), save)
		}(i)
	}
	close(start)
	wg.Wait()
	id, digest, err := repo.LookupLauncherImageRequest(ctx, owner, req.ID)
	require.NoError(t, err)
	require.Equal(t, req.Digest, digest)
	require.NotEmpty(t, id)
	var winners int
	for _, v := range got {
		require.NoError(t, v.err)
		require.Equal(t, id, v.id)
		if v.claimed {
			winners++
		}
	}
	require.Equal(t, 1, winners)
	req.Digest = strings.Repeat("d", 64)
	_, claimed, err = repo.ClaimLauncherImageRequest(ctx, owner, req, "imgtask_conflict", save)
	require.ErrorIs(t, err, service.ErrLauncherImageConflict)
	require.False(t, claimed)
	require.Equal(t, int64(1), saves.Load())
	owner.APIKeyID++
	_, _, err = repo.LookupLauncherImageRequest(ctx, owner, req.ID)
	require.ErrorIs(t, err, service.ErrImageTaskNotFound)
}
