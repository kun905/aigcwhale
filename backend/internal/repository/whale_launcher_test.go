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
func launcherLoopbackDB(t *testing.T) *sql.DB {
	t.Helper()
	if os.Getenv("WHALE_TEST_LOOPBACK") != "1" {
		t.Skip("local PostgreSQL not requested")
	}
	ctx := context.Background()
	const url = "postgres://whale_test@127.0.0.1:57483/"
	admin, e := sql.Open("postgres", url+"postgres?sslmode=disable")
	require.NoError(t, e)
	t.Cleanup(func() { _ = admin.Close() })
	name := fmt.Sprintf("launcher_test_%d", time.Now().UnixNano())
	_, e = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, e)
	t.Cleanup(func() { _, e := admin.Exec("DROP DATABASE " + name); require.NoError(t, e) })
	db, e := sql.Open("postgres", url+name+"?sslmode=disable")
	require.NoError(t, e)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, repository.ApplyMigrations(ctx, db))
	require.NoError(t, repository.ApplyMigrations(ctx, db))
	return db
}

func TestLauncherLocalPostgres(t *testing.T) {
	ctx := context.Background()
	db := launcherLoopbackDB(t)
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
	pair := func(t *testing.T, group int64) (string, string, int64) {
		t.Helper()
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
	a, accessA, idA := pair(t, cheap)
	b, accessB, idB := pair(t, cheap)
	require.NotEqual(t, idA, idB)
	list, e := svc.LauncherDevices(ctx, user)
	require.NoError(t, e)
	require.Len(t, list, 2)
	count, e := repo.CountByUserID(ctx, user)
	require.NoError(t, e)
	require.Equal(t, int64(2), count)
	t.Run("image_service_and_gateway", func(t *testing.T) {
		session, chatToken, deviceID := pair(t, cheap)
		original := cfg.LauncherImage
		defer func() { cfg.LauncherImage = original }()
		cfg.LauncherImage = config.LauncherImageConfig{GroupID: excluded, Models: "gpt-image-2"}
		_, err := db.Exec("UPDATE groups SET allow_image_generation=true WHERE id=$1", excluded)
		require.NoError(t, err)
		state, err := svc.LauncherStatus(ctx, session)
		require.NoError(t, err)
		require.NotNil(t, state.Image)
		require.True(t, state.Image.Available)
		require.Equal(t, []string{"generate_image", "edit_image", "get_image_task"}, state.Image.Operations)
		require.False(t, state.Image.Enabled)
		_, err = svc.LauncherImageAccess(ctx, session)
		require.Error(t, err)
		before, err := repo.CountByUserID(ctx, user)
		require.NoError(t, err)
		require.Equal(t, int64(3), before)
		for range 2 {
			require.NoError(t, svc.SetLauncherImageEnabled(ctx, session, true))
		}
		token, err := svc.LauncherImageAccess(ctx, session)
		require.NoError(t, err)
		require.LessOrEqual(t, len(token), service.MaxAPIKeyCredentialBytes)
		const submit = "/v1/images/generations/async"
		router := gin.New()
		router.Use(gin.HandlerFunc(middleware.NewAPIKeyAuthMiddleware(svc, nil, cfg)))
		router.POST(submit, func(c *gin.Context) { c.Status(http.StatusNoContent) })
		router.GET("/v1/images/tasks/:task_id", func(c *gin.Context) { c.Status(http.StatusNoContent) })
		gateway := func(method, path, credential string) int {
			req := httptest.NewRequest(method, path, nil)
			req.Header.Set("Authorization", "Bearer "+credential)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec.Code
		}
		require.Equal(t, http.StatusNoContent, gateway(http.MethodPost, submit, token))
		require.Equal(t, http.StatusUnauthorized, gateway(http.MethodPost, submit, chatToken))
		imageKey, err := svc.GatewayCredential(ctx, token, http.MethodPost, submit)
		require.NoError(t, err)
		require.True(t, imageKey.LauncherImage)
		require.Equal(t, user, imageKey.UserID)
		require.NotEqual(t, deviceID, imageKey.ID)
		require.Equal(t, excluded, *imageKey.GroupID)
		require.Equal(t, []string{"gpt-image-2"}, imageKey.LauncherImageModels)
		_, err = svc.Update(ctx, imageKey.ID, user, service.UpdateAPIKeyRequest{GroupID: &cheap})
		require.ErrorIs(t, err, service.ErrGroupNotAllowed)
		_, err = svc.GetByKey(ctx, imageKey.Key)
		require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
		_, err = svc.GatewayCredential(ctx, token, http.MethodPost, "/v1/responses")
		require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
		_, err = svc.GatewayCredential(ctx, chatToken, http.MethodPost, submit)
		require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
		chatKey, err := svc.GatewayCredential(ctx, chatToken, http.MethodPost, "/v1/responses")
		require.NoError(t, err)
		require.True(t, chatKey.LauncherImageExclusive)
		require.Equal(t, cheap, *chatKey.GroupID)
		require.NoError(t, svc.SwitchLauncherGroup(ctx, session, premium))
		_, err = db.Exec("UPDATE api_keys SET status='inactive' WHERE id=$1", deviceID)
		require.NoError(t, err)
		require.Equal(t, http.StatusUnauthorized, gateway(http.MethodPost, submit, token))
		require.NoError(t, svc.SetLauncherImageEnabled(ctx, session, false))
		_, err = db.Exec("UPDATE api_keys SET status='active' WHERE id=$1", deviceID)
		require.NoError(t, err)
		require.Equal(t, http.StatusUnauthorized, gateway(http.MethodPost, submit, token))
		require.NoError(t, svc.SetLauncherImageEnabled(ctx, session, true))
		_, err = svc.GatewayCredential(ctx, token, http.MethodPost, submit)
		require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
		pollPath := "/v1/images/tasks/imgtask_" + strings.Repeat("a", 32)
		_, err = db.Exec("UPDATE users SET balance=0 WHERE id=$1", user)
		require.NoError(t, err)
		lowBalanceToken, err := svc.LauncherImageAccess(ctx, session)
		require.NoError(t, err)
		require.Equal(t, http.StatusNoContent, gateway(http.MethodGet, pollPath, lowBalanceToken))
		require.NotEqual(t, http.StatusNoContent, gateway(http.MethodPost, submit, lowBalanceToken))
		_, err = db.Exec("UPDATE users SET balance=17.80 WHERE id=$1", user)
		require.NoError(t, err)
		_, err = db.Exec("UPDATE api_keys SET quota=1,quota_used=1,status='quota_exhausted' WHERE id=$1", imageKey.ID)
		require.NoError(t, err)
		pollToken, err := svc.LauncherImageAccess(ctx, session)
		require.NoError(t, err)
		require.Equal(t, http.StatusNoContent, gateway(http.MethodGet, pollPath, pollToken))
		require.Equal(t, http.StatusUnauthorized, gateway(http.MethodPost, submit, pollToken))
		pollKey, err := svc.GatewayCredential(ctx, pollToken, http.MethodGet, pollPath)
		require.NoError(t, err)
		require.Equal(t, imageKey.ID, pollKey.ID)
		require.Equal(t, excluded, *pollKey.GroupID)
		_, err = svc.GatewayCredential(ctx, pollToken, http.MethodPost, submit)
		require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
		state, err = svc.LauncherStatus(ctx, session)
		require.NoError(t, err)
		require.True(t, state.Image.CanPoll)
		require.False(t, state.Image.CanSubmit)
		require.Equal(t, premium, state.GroupID)
		after, err := repo.CountByUserID(ctx, user)
		require.NoError(t, err)
		require.Equal(t, before+1, after)
		require.NoError(t, svc.LogoutLauncher(ctx, session))
		require.Equal(t, http.StatusUnauthorized, gateway(http.MethodGet, pollPath, pollToken))
		_, err = svc.GatewayCredential(ctx, pollToken, http.MethodGet, pollPath)
		require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
		_, err = svc.GatewayCredential(ctx, chatToken, http.MethodPost, "/v1/responses")
		require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	})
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
