//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type imageDeviceKeys struct {
	service.APIKeyRepository
	service.LauncherRepository
	device      service.LauncherGrant
	binding     service.LauncherImageBinding
	key         service.APIKey
	allocations int
	revoked     bool
}

func (r *imageDeviceKeys) LauncherGrant(_ context.Context, digest string, id int64) (service.LauncherGrant, error) {
	if r.revoked || (digest == "" && id != r.device.KeyID) {
		return service.LauncherGrant{}, service.ErrLauncherDenied
	}
	return r.device, nil
}
func (r *imageDeviceKeys) RevokeLauncherDevice(_ context.Context, uid, id int64) error {
	if uid != r.device.UserID || id != r.device.KeyID || r.revoked {
		return service.ErrLauncherDenied
	}
	r.revoked = true
	return nil
}
func (r *imageDeviceKeys) LauncherTodayCost(context.Context, int64, time.Time) (float64, error) {
	return 0, nil
}
func (r *imageDeviceKeys) GetByID(context.Context, int64) (*service.APIKey, error) {
	id := int64(6)
	return &service.APIKey{ID: r.device.KeyID, UserID: r.device.UserID, Key: r.device.BillingKey, GroupID: &id, Status: service.StatusActive}, nil
}
func (r *imageDeviceKeys) LauncherImageBinding(context.Context, int64, int64) (service.LauncherImageBinding, error) {
	return r.binding, nil
}
func (r *imageDeviceKeys) SetLauncherImage(_ context.Context, uid, device int64, k *service.APIKey, _ int) (service.LauncherImageBinding, error) {
	if device != r.device.KeyID || uid != r.device.UserID {
		return service.LauncherImageBinding{}, service.ErrLauncherDenied
	}
	if k != nil && r.binding.KeyID == 0 {
		r.allocations++
		r.key.Key = k.Key
		r.binding.KeyID, r.binding.BillingKey = r.key.ID, k.Key
	}
	if r.binding.Enabled != (k != nil) {
		r.binding.Epoch++
	}
	r.device.ImageEnabled = k != nil
	r.binding.Enabled = k != nil
	return r.binding, nil
}
func (r *imageDeviceKeys) TouchLauncherDevice(context.Context, int64) error { return nil }
func (r *imageDeviceKeys) GetByKeyForAuth(ctx context.Context, key string) (*service.APIKey, error) {
	if key == r.device.BillingKey {
		textKey, _ := r.GetByID(ctx, r.device.KeyID)
		textKey.User = r.key.User
		textKey.Group = &service.Group{ID: *textKey.GroupID, Platform: service.PlatformOpenAI, Status: service.StatusActive}
		return textKey, nil
	}
	if key != r.binding.BillingKey {
		return nil, service.ErrAPIKeyNotFound
	}
	return &r.key, nil
}

type imageUsers struct {
	service.UserRepository
	u *service.User
}

func (r imageUsers) GetByID(context.Context, int64) (*service.User, error) { return r.u, nil }

type imageGroups struct {
	service.GroupRepository
	g *service.Group
}

func (r imageGroups) GetByIDLite(context.Context, int64) (*service.Group, error) { return r.g, nil }
func (r imageGroups) ListActive(context.Context) ([]service.Group, error) {
	return []service.Group{*r.g, {ID: 6, Platform: service.PlatformOpenAI, Status: service.StatusActive}}, nil
}

type imageSubscriptions struct {
	service.UserSubscriptionRepository
}

func (imageSubscriptions) ListActiveByUserID(context.Context, int64) ([]service.UserSubscription, error) {
	return nil, nil
}

type launcherImageHTTPFixture struct {
	t       *testing.T
	cfg     *config.Config
	keys    *imageDeviceKeys
	svc     *service.APIKeyService
	tasks   *service.ImageTaskService
	router  *gin.Engine
	session string
}

func newLauncherImageHTTPFixture(t *testing.T, deviceID int64) *launcherImageHTTPFixture {
	t.Helper()
	cfg := &config.Config{LauncherImage: config.LauncherImageConfig{GroupID: 14, Models: "gpt-image-2,gpt-image-2.5-sunburst,gpt-image-2.5-flare,gpt-image-2.6-sunburst,gpt-image-2.6-flare"}}
	cfg.JWT.Secret = strings.Repeat("test-only-", 5)
	user := &service.User{ID: 1, Balance: 2, Status: service.StatusActive, TokenVersionResolved: true}
	group := &service.Group{ID: 14, Name: "Test Images", Platform: service.PlatformOpenAI, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, AllowImageGeneration: true}
	keys := &imageDeviceKeys{
		device: service.LauncherGrant{KeyID: deviceID, UserID: 1, BillingKey: "aw-device:" + strings.Repeat("a", 64), ExpiresAt: time.Now().Add(time.Hour)},
		key:    service.APIKey{ID: 11, UserID: 1, User: user, GroupID: &group.ID, Group: group, Status: service.StatusActive},
	}
	svc := service.NewAPIKeyService(keys, imageUsers{u: user}, imageGroups{g: group}, imageSubscriptions{}, nil, nil, cfg)
	tasks := service.NewImageTaskService(nil)
	h := ProvideAPIKeyHandler(svc, tasks)
	router := gin.New()
	router.GET("/status", h.LauncherStatus)
	router.POST("/image", h.LauncherImage)
	router.POST("/image-token", h.LauncherImageToken)
	router.POST("/logout", h.LauncherLogout)
	return &launcherImageHTTPFixture{
		t: t, cfg: cfg, keys: keys, svc: svc, tasks: tasks, router: router,
		session: "awdev_" + strings.Repeat("b", 64),
	}
}

func (f *launcherImageHTTPFixture) call(path, body string, code int) string {
	t := f.t
	t.Helper()
	method := "POST"
	if path == "/status" {
		method = "GET"
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if f.session != "" {
		req.Header.Set("Authorization", "Bearer "+f.session)
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	require.Equal(t, code, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "aw-device:")
	if f.session != "" {
		require.NotContains(t, w.Body.String(), f.session)
	}
	if code == 200 {
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
	return w.Body.String()
}

func (f *launcherImageHTTPFixture) status() service.LauncherImageStatus {
	t := f.t
	t.Helper()
	var out struct {
		Data service.LauncherStatus `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(f.call("/status", "", 200)), &out))
	require.True(t, out.Data.Enabled)
	require.Equal(t, f.keys.device.KeyID, out.Data.KeyID)
	require.EqualValues(t, 6, out.Data.GroupID)
	require.NotNil(t, out.Data.Image)
	return *out.Data.Image
}

func (f *launcherImageHTTPFixture) token() string {
	t := f.t
	t.Helper()
	var out struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(f.call("/image-token", "{}", 200)), &out))
	require.True(t, strings.HasPrefix(out.Data.Token, "awi1_"))
	return out.Data.Token
}

func TestLauncherImageAllDevicesRequiresPairingAndConsent(t *testing.T) {
	ctx := context.Background()
	f := newLauncherImageHTTPFixture(t, 10)
	f.tasks.WithLauncherRequests(&launcherTestLedger{})
	const enable = `{"enabled":true}`
	const disable = `{"enabled":false}`
	pilot := map[int64]struct{}{9: {}}
	f.cfg.LauncherImage.DeviceIDs = pilot
	require.NotContains(t, f.call("/status", "", 200), `"image"`)
	f.call("/image", enable, http.StatusForbidden)

	// A paired device outside the original pilot may now opt in. Opening
	// enrollment does not grant access or allocate a key automatically.
	f.cfg.LauncherImage.DeviceIDs = nil
	f.cfg.LauncherImage.AllDevices = true
	anonymous := *f
	anonymous.session = ""
	anonymous.call("/status", "", http.StatusUnauthorized)
	anonymous.call("/image", enable, http.StatusUnauthorized)
	anonymous.call("/image-token", "{}", http.StatusUnauthorized)
	offer := f.status()
	require.True(t, offer.Available)
	require.EqualValues(t, 14, offer.GroupID)
	require.False(t, offer.Enabled)
	require.False(t, offer.CanSubmit)
	f.call("/image-token", "{}", http.StatusForbidden)
	require.Zero(t, f.keys.allocations)
	f.call("/image", enable, http.StatusOK)
	require.True(t, f.status().CanSubmit)
	first := f.token()
	for _, path := range []string{launcherGenerate, launcherEdit} {
		key, err := f.svc.GatewayCredential(ctx, first, http.MethodPost, path)
		require.NoError(t, err)
		require.True(t, key.LauncherImage)
		require.Equal(t, f.keys.binding.KeyID, key.ID)
		require.NotEqual(t, f.keys.device.KeyID, key.ID)
	}
	_, err := f.svc.GatewayCredential(ctx, first, http.MethodPost, "/v1/responses")
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	f.keys.key.User.Balance = 0
	f.call("/image-token", "{}", http.StatusForbidden)
	f.keys.key.User.Balance = 2

	// Rolling back to the pilot immediately blocks the still-valid ticket.
	// Turning off the binding also invalidates it across a later reopening.
	f.cfg.LauncherImage.AllDevices = false
	f.cfg.LauncherImage.DeviceIDs = pilot
	require.Equal(t, service.LauncherImageStatus{Enabled: true}, f.status())
	f.call("/image-token", "{}", http.StatusForbidden)
	_, err = f.svc.GatewayCredential(ctx, first, http.MethodPost, launcherGenerate)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	f.call("/image", disable, http.StatusOK)
	f.cfg.LauncherImage.DeviceIDs = nil
	f.cfg.LauncherImage.AllDevices = true
	f.call("/image", enable, http.StatusOK)
	require.Equal(t, 1, f.keys.allocations)
	_, err = f.svc.GatewayCredential(ctx, first, http.MethodPost, launcherEdit)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)

	current := f.token()
	_, err = f.svc.GatewayCredential(ctx, current, http.MethodPost, launcherEdit)
	require.NoError(t, err)
	f.call("/logout", "{}", http.StatusOK)
	f.call("/status", "", http.StatusUnauthorized)
	f.call("/image", enable, http.StatusUnauthorized)
	f.call("/image-token", "{}", http.StatusUnauthorized)
	_, err = f.svc.GatewayCredential(ctx, current, http.MethodPost, launcherEdit)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
}

func TestLauncherImageHTTPAndCredentialBoundary(t *testing.T) {
	ctx := context.Background()
	f := newLauncherImageHTTPFixture(t, 9)
	cfg, keys, svc, tasks, session := f.cfg, f.keys, f.svc, f.tasks, f.session
	user, group := keys.key.User, keys.key.Group
	call, status, token := f.call, f.status, f.token
	require.NotContains(t, call("/status", "", 200), "\"image\"")
	cfg.LauncherImage.DeviceIDs = map[int64]struct{}{keys.device.KeyID: {}}
	require.False(t, status().Available)
	call("/image", `{"enabled":true}`, http.StatusServiceUnavailable)
	call("/image-token", "{}", http.StatusServiceUnavailable)
	tasks.WithLauncherRequests(&launcherTestLedger{})
	require.True(t, status().Available)
	require.False(t, status().Enabled)
	call("/image", `{"enabled":false,"enabled":true}`, 400)
	for _, bad := range []string{`{}`, `{"enabled":null}`, `{"enabled":"true"}`, `{"enabled":true,"group_id":20}`, `{"enabled":true}{}`} {
		call("/image", bad, 400)
	}
	call("/image-token", "{}", 403)
	require.Zero(t, keys.allocations)
	// The allowlist uses the parent device's text key ID, never the user,
	// image key or group ID. A denied device does not see an offer.
	blocked := map[int64]struct{}{user.ID: {}, keys.key.ID: {}, group.ID: {}}
	cfg.LauncherImage.DeviceIDs = blocked
	require.NotContains(t, call("/status", "", 200), "\"image\"")
	call("/image", "{\"enabled\":true}", 403)
	call("/image-token", "{}", 403)
	require.Zero(t, keys.allocations)
	cfg.LauncherImage.DeviceIDs = map[int64]struct{}{}
	require.NotContains(t, call("/status", "", 200), "\"image\"")
	call("/image", "{\"enabled\":true}", 403)
	require.Zero(t, keys.allocations)
	allow := map[int64]struct{}{keys.device.KeyID: {}}
	cfg.LauncherImage.DeviceIDs = allow
	require.True(t, status().Available)
	group.IsExclusive = true
	call("/image", `{"enabled":true}`, 403)
	group.IsExclusive = false
	call("/image", `{"enabled":true}`, 200)
	call("/image", `{"enabled":true}`, 200)
	require.Equal(t, 1, keys.allocations)
	require.True(t, status().CanSubmit)
	require.False(t, status().CanPoll)
	require.Equal(t, "local", status().Mode)
	require.Equal(t, "balance", status().Billing)
	offered := []string{"gpt-image-2", "gpt-image-2.5-sunburst", "gpt-image-2.5-flare", "gpt-image-2.6-sunburst", "gpt-image-2.6-flare"}
	require.Equal(t, offered, status().Models)
	first := token()
	dtoKey := dto.APIKeyFromService(&keys.key)
	require.True(t, dtoKey.LauncherImage)
	require.Equal(t, "aw-device:managed", dtoKey.Key)
	for _, path := range []string{launcherGenerate, launcherEdit} {
		key, err := svc.GatewayCredential(ctx, first, "POST", path)
		require.NoError(t, err)
		require.True(t, key.LauncherImage)
		require.Equal(t, offered, key.LauncherImageModels)
		require.Equal(t, keys.binding.KeyID, key.ID)
	}
	for _, path := range []string{"/v1/responses", "/v1/responses/compact", "/v1/models", "/v1/images/generations", "/v1/images/batches", "/images/edits/async", "/v1/images/generations/async", "/v1/images/edits/async", "/images/generations/local", "/v1/images/tasks/req_11111111-2222-3333-4444-555555555555", "/v1/images/tasks/other", "/api/v1/mcp"} {
		for _, verb := range []string{"GET", "POST"} {
			_, err := svc.GatewayCredential(ctx, first, verb, path)
			require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
		}
	}
	_, err := svc.GetByKey(ctx, first)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	user.Balance = 0
	call("/image-token", "{}", 403)
	user.Balance = 2
	keys.key.Status = service.StatusAPIKeyQuotaExhausted
	require.False(t, status().CanSubmit)
	require.False(t, status().CanPoll)
	require.Equal(t, "local", status().Mode)
	call("/image-token", "{}", 403)
	_, err = svc.GatewayCredential(ctx, first, "POST", launcherGenerate)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	call("/image", `{"enabled":false}`, 200)
	require.False(t, status().CanPoll)
	keys.key.Status = service.StatusActive
	call("/image", `{"enabled":true}`, 200)
	require.Equal(t, 1, keys.allocations)
	_, err = svc.GatewayCredential(ctx, first, "POST", launcherGenerate)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	current := token()
	group.AllowImageGeneration = false
	_, err = svc.GatewayCredential(ctx, current, "POST", launcherGenerate)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	require.False(t, status().CanSubmit)
	group.AllowImageGeneration = true

	// Removal takes effect even for signed, unexpired tokens. The user
	// can still chat, see that the previous binding is on, and disable it.
	cfg.LauncherImage.DeviceIDs = blocked
	require.Equal(t, service.LauncherImageStatus{Enabled: true}, status())
	call("/image", "{\"enabled\":true}", 403)
	call("/image-token", "{}", 403)
	for _, path := range []string{launcherGenerate, launcherEdit} {
		_, err = svc.GatewayCredential(ctx, current, "POST", path)
		require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	}
	chat, err := svc.LauncherAccess(ctx, session)
	require.NoError(t, err)
	textKey, err := svc.GatewayCredential(ctx, chat, "POST", "/v1/responses")
	require.NoError(t, err)
	require.Equal(t, keys.device.KeyID, textKey.ID)
	require.False(t, textKey.LauncherImage)
	call("/image", "{\"enabled\":false}", 200)
	require.False(t, keys.binding.Enabled)
	require.NotContains(t, call("/status", "", 200), "\"image\"")
	_, err = svc.GatewayCredential(ctx, chat, "POST", "/v1/responses")
	require.NoError(t, err)
	cfg.LauncherImage.DeviceIDs = allow
	call("/image", "{\"enabled\":true}", 200)
	require.Equal(t, 1, keys.allocations)
	_, err = svc.GatewayCredential(ctx, current, "POST", launcherEdit)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	current = token()
	user.TokenVersion++
	call("/image-token", "{}", 401)
	_, err = svc.GatewayCredential(ctx, current, "POST", launcherGenerate)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
}
