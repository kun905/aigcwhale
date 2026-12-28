//go:build unit

package repository_test

import (
	"context"
	"crypto/sha256"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"fmt"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLauncherVideoLocalPostgres(t *testing.T) {
	ctx := context.Background()
	db := launcherLoopbackDB(t)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	repo := repository.NewAPIKeyRepository(client, db)
	devices := repo.(service.LauncherRepository)
	images := repo.(service.LauncherImageRepository)
	videos := repo.(service.LauncherVideoRepository)
	var uid, chat, image, video, account int64
	require.NoError(t, db.QueryRow(`INSERT INTO users(email,password_hash,balance) VALUES ('video@example.test','test',10) RETURNING id`).Scan(&uid))
	for name, target := range map[string]*int64{"chat": &chat, "image": &image, "video": &video} {
		require.NoError(t, db.QueryRow(`INSERT INTO groups(name,platform,allow_image_generation,rate_multiplier) VALUES($1,'openai',true,1.5) RETURNING id`, name).Scan(target))
	}
	require.NoError(t, db.QueryRow(`INSERT INTO accounts(name,platform,type) VALUES ('video','openai','apikey') RETURNING id`).Scan(&account))
	_, err := db.Exec(`INSERT INTO account_groups(account_id,group_id) VALUES ($1,$2)`, account, video)
	require.NoError(t, err)
	expires := time.Now().Add(time.Hour)
	key := func(kind string, group *int64) *service.APIKey {
		return &service.APIKey{UserID: uid, Key: "aw-device:" + kind + fmt.Sprintf("%064x", 11), Name: "Test", GroupID: group, Status: service.StatusActive, ExpiresAt: &expires}
	}
	parent := key("", &chat)
	grant := service.LauncherGrant{UserID: uid, ID: strings.Repeat("c", 64), ExpiresAt: expires}
	require.NoError(t, devices.CreateLauncherDevice(ctx, parent, grant, time.Now().Add(time.Minute)))
	exchanged, err := devices.ExchangeLauncherDevice(ctx, grant.ID, strings.Repeat("a", 64))
	require.NoError(t, err)
	require.True(t, exchanged)
	pic, err := images.SetLauncherImage(ctx, uid, parent.ID, key("image:", &image), 5)
	require.NoError(t, err)
	_, err = videos.SetLauncherVideo(ctx, uid, parent.ID, key("image:", &video), 5)
	require.ErrorIs(t, err, service.ErrLauncherDenied)
	clip, err := videos.SetLauncherVideo(ctx, uid, parent.ID, key("video:", &video), 5)
	require.NoError(t, err)
	require.NotEqual(t, pic.KeyID, clip.KeyID)
	require.NotEqual(t, parent.ID, clip.KeyID)
	state, err := devices.LauncherGrant(ctx, "", parent.ID)
	require.NoError(t, err)
	require.True(t, state.VideoEnabled && state.ImageEnabled)
	list, err := devices.LauncherDevices(ctx, uid)
	require.NoError(t, err)
	require.NotNil(t, list[0].VideoEnabled)
	require.True(t, *list[0].VideoEnabled && list[0].ImageEnabled)
	off, err := videos.SetLauncherVideo(ctx, uid, parent.ID, nil, 5)
	require.NoError(t, err)
	require.False(t, off.Enabled)
	unchanged, err := images.LauncherImageBinding(ctx, uid, parent.ID)
	require.NoError(t, err)
	require.Equal(t, pic, unchanged)
	store := repository.NewRHVideoStore(db)
	task := service.RHVideoTask{ID: "rhv_unit", IdempotencyKey: "one", RequestHash: strings.Repeat("a", 64), Model: "rh-seedance-2.0-mini", UpstreamModel: "seedance-2.0-global-mini", Resolution: "480p", DurationSeconds: 4, HoldBalance: 2.10, RateMultiplier: 1.5, BalancePerUSD: service.RHVideoBalancePerUSD, UserID: uid, APIKeyID: clip.KeyID, GroupID: video, AccountID: account, LauncherDeviceID: parent.ID, LauncherEpoch: clip.Epoch}
	rejected := func() {
		t.Helper()
		_, newOrder, err := store.Reserve(ctx, &task, 1, 1)
		require.ErrorIs(t, err, service.ErrRHVideoUnsupported)
		require.False(t, newOrder)
	}
	rejected()
	on, err := videos.SetLauncherVideo(ctx, uid, parent.ID, key("video:", &video), 5)
	require.NoError(t, err)
	require.Equal(t, clip.KeyID, on.KeyID)
	require.Greater(t, on.Epoch, clip.Epoch)
	rejected()
	task.LauncherEpoch = on.Epoch
	_, newOrder, err := store.Reserve(ctx, &task, 1, 1)
	require.NoError(t, err)
	require.True(t, newOrder)
	_, newOrder, err = store.Reserve(ctx, &task, 1, 1)
	require.NoError(t, err)
	require.False(t, newOrder)
	var frozen float64
	require.NoError(t, db.QueryRow(`SELECT frozen_balance FROM users WHERE id=$1`, uid).Scan(&frozen))
	require.Equal(t, 2.10, frozen)
	require.NoError(t, devices.RevokeLauncherDevice(ctx, uid, parent.ID))
	rejected()
	var active int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM api_keys WHERE user_id=$1 AND status='active'`, uid).Scan(&active))
	require.Zero(t, active)
	// Already accepted work and billing records survive device revocation.
	_, err = store.Get(ctx, task.ID, uid, on.KeyID, video)
	require.NoError(t, err)
}

// Exercise the real Ent projections, launcher session, gateway auth middleware
// and billing ledger together, without selecting or contacting a real account.
func TestLauncherVideoServiceLocalPostgres(t *testing.T) {
	ctx := context.Background()
	db := launcherLoopbackDB(t)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.JWT.Secret = strings.Repeat("test-only-", 5)
	repo := repository.NewAPIKeyRepository(client, db)
	svc := service.NewAPIKeyService(repo, repository.NewUserRepository(client, db), repository.NewGroupRepository(client, db),
		repository.NewUserSubscriptionRepository(client), repository.NewUserGroupRateRepository(db), nil, cfg)
	var uid, aid int64
	require.NoError(t, db.QueryRow(`INSERT INTO users(email,password_hash,balance) VALUES('clip@example.test','test',2.10) RETURNING id`).Scan(&uid))
	require.NoError(t, db.QueryRow(`INSERT INTO accounts(name,platform,type) VALUES ('video','openai','apikey') RETURNING id`).Scan(&aid))
	_, err := db.Exec(`INSERT INTO groups(id,name,platform,rate_multiplier,is_exclusive,allow_image_generation,model_allowlist) VALUES
      (6,'standard','openai',1,false,false,'{}'),
      (33,'video','openai',1.5,false,true,'{"enabled":true,"models":["rh-seedance-2.0-mini"]}')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO account_groups(account_id,group_id) VALUES($1,33)`, aid)
	require.NoError(t, err)
	pair := func() (string, int64) {
		p, e := svc.StartLauncher()
		require.NoError(t, e)
		require.NoError(t, svc.ApproveLauncher(ctx, uid, p.Ticket))
		session, e := svc.ExchangeLauncher(ctx, p.Secret)
		require.NoError(t, e)
		require.NoError(t, svc.SwitchLauncherGroup(ctx, session, 6))
		status, e := svc.LauncherStatus(ctx, session)
		require.NoError(t, e)
		require.Nil(t, status.Video)
		return session, status.KeyID
	}
	session, device := pair()
	other, otherID := pair()
	cfg.LauncherVideo = config.LauncherVideoConfig{GroupID: 33, DeviceIDs: map[int64]struct{}{device: {}}}
	require.ErrorIs(t, svc.SetLauncherVideoEnabled(ctx, other, true), service.ErrLauncherGroup)
	devices, err := svc.LauncherDevices(ctx, uid)
	require.NoError(t, err)
	require.Len(t, devices, 2)
	for _, d := range devices {
		if d.KeyID == device {
			require.NotNil(t, d.VideoEnabled)
			require.False(t, *d.VideoEnabled)
		} else {
			require.Equal(t, otherID, d.KeyID)
			require.Nil(t, d.VideoEnabled)
		}
	}
	outside, err := svc.LauncherStatus(ctx, other)
	require.NoError(t, err)
	require.Nil(t, outside.Video)
	status, err := svc.LauncherStatus(ctx, session)
	require.NoError(t, err)
	require.NotNil(t, status.Video)
	require.True(t, status.Video.Available)
	require.False(t, status.Video.Enabled)
	require.Equal(t, []string{"rh-seedance-2.0-mini"}, status.Video.Models)
	require.NoError(t, svc.SetLauncherVideoEnabled(ctx, session, true))
	status, err = svc.LauncherStatus(ctx, session)
	require.NoError(t, err)
	require.True(t, status.Video.CanSubmit && status.Video.CanPoll)
	require.EqualValues(t, 6, status.GroupID)
	const body = `{"model":"rh-seedance-2.0-mini","duration":4,"resolution":"480p","ratio":"16:9","generate_audio":false,"content":[{"type":"text","text":"山与海"}]}`
	const idem = "0123456789abcdef0123456789abcdef"
	const tid = "rhv_7c2b2cbb-7cd8-4430-8d23-286e5a6eb627"
	hash := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	preview := fmt.Sprintf(`{"model":"rh-seedance-2.0-mini","duration":4,"resolution":"480p","ratio":"16:9","generate_audio":false,"request_sha256":"%s"}`, hash(body))
	q, err := svc.LauncherVideoEstimate(ctx, session, idem, []byte(preview))
	require.NoError(t, err)
	require.NotEmpty(t, q.Token)
	require.Equal(t, 2.10, q.HoldBalance)
	const tasks = service.LauncherVideoTasks
	const lookup = tasks + "/" + service.LauncherVideoLookupPrefix + idem
	store := repository.NewRHVideoStore(db)
	runtime := service.NewRHVideoRuntime(&service.OpenAIGatewayService{}, store, nil)
	router := gin.New()
	router.Use(gin.HandlerFunc(middleware.NewAPIKeyAuthMiddleware(svc, nil, cfg)))
	var billingID int64
	router.POST(tasks, func(c *gin.Context) {
		k, ok := middleware.GetAPIKeyFromContext(c)
		require.True(t, ok)
		require.True(t, k.CheckVideoQuote(c.GetHeader("Idempotency-Key"), []byte(body)))
		billingID = k.ID
		b, e := repo.(service.LauncherVideoRepository).LauncherVideoBinding(ctx, uid, device)
		require.NoError(t, e)
		require.Equal(t, b.KeyID, k.ID)
		task := &service.RHVideoTask{ID: tid, IdempotencyKey: hash(idem), RequestHash: hash(body), Model: q.Model,
			UpstreamModel: "seedance-2.0-global-mini", Resolution: q.Resolution, DurationSeconds: q.Duration, HoldBalance: q.HoldBalance,
			RateMultiplier: k.Group.RateMultiplier, BalancePerUSD: service.RHVideoBalancePerUSD, UserID: k.UserID, APIKeyID: k.ID,
			GroupID: *k.GroupID, AccountID: aid, LauncherDeviceID: device, LauncherEpoch: b.Epoch}
		_, created, e := store.Reserve(ctx, task, 1, 1)
		require.NoError(t, e)
		if created {
			c.Status(201)
		} else {
			c.Status(200)
		}
	})
	router.GET(tasks+"/:id", func(c *gin.Context) {
		k, ok := middleware.GetAPIKeyFromContext(c)
		require.True(t, ok)
		saved, e := runtime.Get(ctx, k, c.Param("id"))
		if e != nil {
			require.ErrorIs(t, e, service.ErrRHVideoNotFound)
			c.Status(404)
			return
		}
		require.Equal(t, tid, saved.ID)
		c.Status(200)
	})
	call := func(method, path, token string, code int) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		if method == "POST" {
			req.Header.Set("Idempotency-Key", idem)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, code, w.Code, w.Body.String())
	}
	call("POST", tasks, q.Token, 201)
	call("POST", tasks, q.Token, 200)
	require.NotEqual(t, device, billingID)
	require.NoError(t, svc.SetLauncherVideoEnabled(ctx, session, false))
	call("POST", tasks, q.Token, 401)
	delete(cfg.LauncherVideo.DeviceIDs, device)
	paused, err := svc.LauncherStatus(ctx, session)
	require.NoError(t, err)
	require.NotNil(t, paused.Video)
	require.True(t, paused.Video.CanPoll)
	require.False(t, paused.Video.Available || paused.Video.CanSubmit || paused.Video.Enabled)
	read, err := svc.LauncherVideoReadAccess(ctx, session)
	require.NoError(t, err)
	call("GET", lookup, read, 200)
	call("GET", tasks+"/"+tid, read, 200)
	call("POST", tasks, read, 401)
	cfg.LauncherVideo.DeviceIDs[otherID] = struct{}{}
	require.NoError(t, svc.SetLauncherVideoEnabled(ctx, other, true))
	otherRead, err := svc.LauncherVideoReadAccess(ctx, other)
	require.NoError(t, err)
	call("GET", lookup, otherRead, 404)
	call("GET", tasks+"/"+tid, otherRead, 404)
	require.NoError(t, svc.LogoutLauncher(ctx, session))
	call("GET", lookup, read, 401)
	require.NoError(t, store.Fail(ctx, tid, "test_rejected"))
	var available, frozen float64
	require.NoError(t, db.QueryRow(`SELECT balance,frozen_balance FROM users WHERE id=$1`, uid).Scan(&available, &frozen))
	require.Equal(t, 2.10, available)
	require.Zero(t, frozen)
}
