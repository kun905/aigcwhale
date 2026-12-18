//go:build unit

package repository_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// Opt in only with an ephemeral loopback PostgreSQL test cluster. No environment
// connection string, no production schema or data. Each test owns a fresh DB.
func TestLauncherLocalPostgres(t *testing.T) {
	if os.Getenv("WHALE_TEST_LOOPBACK") != "1" {
		t.Skip("local PostgreSQL not requested")
	}
	ctx := context.Background()
	const url = "postgres://whale_test@127.0.0.1:57483/"
	admin, e := sql.Open("postgres", url+"postgres?sslmode=disable")
	require.NoError(t, e)
	defer admin.Close()
	name := fmt.Sprintf("launcher_test_%d", time.Now().UnixNano())
	_, e = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, e)
	defer func() { _, e := admin.Exec("DROP DATABASE " + name); require.NoError(t, e) }()
	db, e := sql.Open("postgres", url+name+"?sslmode=disable")
	require.NoError(t, e)
	defer db.Close()
	require.NoError(t, repository.ApplyMigrations(ctx, db))
	require.NoError(t, repository.ApplyMigrations(ctx, db))
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.JWT.Secret = strings.Repeat("test-only-", 5)
	repo := repository.NewAPIKeyRepository(client, db)
	svc := service.NewAPIKeyService(repo, repository.NewUserRepository(client, db), repository.NewGroupRepository(client, db),
		repository.NewUserSubscriptionRepository(client), repository.NewUserGroupRateRepository(db), nil, cfg)
	var user int64
	cheap, standard, premium, excluded := int64(3), int64(6), int64(25), int64(14)
	require.NoError(t, db.QueryRow(`INSERT INTO users(email,password_hash,balance) VALUES('lin@example.test','test',17.80) RETURNING id`).Scan(&user))
	for _, g := range []struct {
		name    string
		id      int64
		rate    float64
		private bool
	}{{"budget", cheap, 0.5, false}, {"standard", standard, 0.7, false}, {"premium", premium, 1.2, false}, {"other-public", excluded, 0.01, false}} {
		_, e := db.Exec(`INSERT INTO groups(id,name,platform,rate_multiplier,is_exclusive) VALUES($1,$2,'openai',$3,$4)`, g.id, g.name, g.rate, g.private)
		require.NoError(t, e)
	}
	pair := func(group int64) (string, string, int64) {
		p, e := svc.StartLauncher()
		require.NoError(t, e)
		_, e = svc.ExchangeLauncher(ctx, p.Secret)
		require.ErrorIs(t, e, service.ErrLauncherPending)
		code, e := svc.LauncherPreview(p.Ticket)
		require.NoError(t, e)
		require.Equal(t, p.Code, code)
		require.ErrorIs(t, svc.ApproveLauncher(ctx, user, p.Ticket+"0"), service.ErrLauncherDenied)
		require.NoError(t, svc.ApproveLauncher(ctx, user, p.Ticket))
		require.ErrorIs(t, svc.ApproveLauncher(ctx, user, p.Ticket), service.ErrLauncherDenied)
		session, e := svc.ExchangeLauncher(ctx, p.Secret)
		require.NoError(t, e)
		_, e = svc.ExchangeLauncher(ctx, p.Secret)
		require.ErrorIs(t, e, service.ErrLauncherPending)
		st, e := svc.LauncherStatus(ctx, session)
		require.NoError(t, e)
		require.Zero(t, st.GroupID)
		require.False(t, st.Enabled)
		require.Len(t, st.Groups, 3)
		require.Equal(t, []int64{cheap, standard, premium}, []int64{st.Groups[0].ID, st.Groups[1].ID, st.Groups[2].ID})
		require.Equal(t, "GPT Pro 200", st.Groups[2].Name)
		_, e = svc.LauncherAccess(ctx, session)
		require.ErrorIs(t, e, service.ErrLauncherGroup)
		require.NoError(t, svc.SwitchLauncherGroup(ctx, session, group))
		st, e = svc.LauncherStatus(ctx, session)
		require.NoError(t, e)
		require.Equal(t, group, st.GroupID)
		require.True(t, st.Enabled)
		require.Equal(t, 17.8, st.Balance)
		tok, e := svc.LauncherAccess(ctx, session)
		require.NoError(t, e)
		require.LessOrEqual(t, len(tok), service.MaxAPIKeyCredentialBytes)
		return session, tok, st.KeyID
	}
	a, accessA, idA := pair(cheap)
	b, accessB, idB := pair(cheap)
	require.NotEqual(t, idA, idB)
	list, e := svc.LauncherDevices(ctx, user)
	require.NoError(t, e)
	require.Len(t, list, 2)
	count, e := repo.CountByUserID(ctx, user)
	require.NoError(t, e)
	require.Equal(t, int64(2), count)
	require.ErrorIs(t, svc.SwitchLauncherGroup(ctx, a, excluded), service.ErrLauncherGroup)
	_, e = svc.Update(ctx, idA, user, service.UpdateAPIKeyRequest{GroupID: &excluded})
	require.ErrorIs(t, e, service.ErrGroupNotAllowed)
	// Legacy devices outside the catalog cannot use an old model token.
	_, e = db.Exec("UPDATE api_keys SET group_id=$1 WHERE id=$2", excluded, idA)
	require.NoError(t, e)
	_, e = svc.GatewayCredential(ctx, accessA, "POST", "/v1/responses")
	require.ErrorIs(t, e, service.ErrAPIKeyNotFound)
	_, e = svc.LauncherAccess(ctx, a)
	require.ErrorIs(t, e, service.ErrLauncherGroup)
	st, e := svc.LauncherStatus(ctx, a)
	require.NoError(t, e)
	require.Zero(t, st.GroupID)
	require.False(t, st.Enabled)
	_, e = db.Exec("UPDATE groups SET is_exclusive=true WHERE id=$1", standard)
	require.NoError(t, e)
	require.ErrorIs(t, svc.SwitchLauncherGroup(ctx, a, standard), service.ErrLauncherGroup)
	st, e = svc.LauncherStatus(ctx, a)
	require.NoError(t, e)
	require.Len(t, st.Groups, 2)
	require.NoError(t, svc.SwitchLauncherGroup(ctx, a, premium))
	key, e := svc.GatewayCredential(ctx, accessA, "POST", "/v1/responses")
	require.NoError(t, e)
	require.Equal(t, premium, *key.GroupID)
	other, e := svc.GatewayCredential(ctx, accessB, "GET", "/v1/models")
	require.NoError(t, e)
	require.Equal(t, cheap, *other.GroupID)
	_, e = svc.GatewayCredential(ctx, accessA, "GET", "/v1/responses")
	require.Error(t, e)
	_, e = svc.GatewayCredential(ctx, accessA, "POST", "/v1/images/generations")
	require.Error(t, e)
	_, e = svc.GatewayCredential(ctx, accessA+"x", "POST", "/v1/responses")
	require.Error(t, e)
	_, e = svc.GetByKey(ctx, key.Key)
	require.ErrorIs(t, e, service.ErrAPIKeyNotFound)
	_, e = svc.GetByKey(ctx, a)
	require.ErrorIs(t, e, service.ErrAPIKeyNotFound)
	_, e = svc.LauncherStatus(ctx, accessA)
	require.ErrorIs(t, e, service.ErrLauncherDenied)
	require.ErrorIs(t, svc.RevokeLauncher(ctx, user+1, idA), service.ErrLauncherDenied)
	router := gin.New()
	router.POST("/v1/responses", gin.HandlerFunc(middleware.NewAPIKeyAuthMiddleware(svc, nil, cfg)), func(c *gin.Context) { c.Status(204) })
	gateway := func(credential string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		req.Header.Set("Authorization", "Bearer "+credential)
		router.ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, 204, gateway(accessA))
	require.Equal(t, 401, gateway(key.Key))
	require.Equal(t, 401, gateway(a))
	_, e = db.Exec("UPDATE users SET balance=0 WHERE id=$1", user)
	require.NoError(t, e)
	require.NotEqual(t, 204, gateway(accessA))
	_, e = db.Exec("UPDATE users SET balance=1 WHERE id=$1", user)
	require.NoError(t, e)
	_, e = db.Exec("UPDATE api_keys SET quota=0.2,quota_used=0.2 WHERE id=$1", idA)
	require.NoError(t, e)
	require.NotEqual(t, 204, gateway(accessA))
	require.NoError(t, svc.SwitchLauncherGroup(ctx, a, cheap))
	require.NotEqual(t, 204, gateway(accessA))
	require.NoError(t, svc.LogoutLauncher(ctx, a))
	_, e = svc.LauncherStatus(ctx, a)
	require.ErrorIs(t, e, service.ErrLauncherDenied)
	require.Equal(t, 401, gateway(accessA))
	require.Equal(t, 204, gateway(accessB))
	_, e = db.Exec("UPDATE users SET password_hash='new-test' WHERE id=$1", user)
	require.NoError(t, e)
	_, e = svc.LauncherAccess(ctx, b)
	require.ErrorIs(t, e, service.ErrLauncherDenied)
	require.Equal(t, 401, gateway(accessB))
	cfg.RunMode = config.RunModeSimple
	_, e = svc.StartLauncher()
	require.Error(t, e)
}
