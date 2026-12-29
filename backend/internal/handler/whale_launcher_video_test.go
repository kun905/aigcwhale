//go:build unit

package handler

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type videoDeviceKeys struct{ *imageDeviceKeys }

func (r *videoDeviceKeys) LauncherImageBinding(context.Context, int64, int64) (service.LauncherImageBinding, error) {
	return service.LauncherImageBinding{}, nil
}
func (r *videoDeviceKeys) LauncherVideoBinding(context.Context, int64, int64) (service.LauncherVideoBinding, error) {
	return r.binding, nil
}
func (r *videoDeviceKeys) SetLauncherVideo(ctx context.Context, uid, device int64, k *service.APIKey, max int) (service.LauncherVideoBinding, error) {
	prev := r.device.ImageEnabled
	b, err := r.SetLauncherImage(ctx, uid, device, k, max)
	r.device.ImageEnabled = prev
	r.device.VideoEnabled = b.Enabled
	r.device.VideoBound = b.KeyID != 0
	return b, err
}

type videoRecoveryFixture struct{ service.RHVideoStore }

func (videoRecoveryFixture) GetByIdempotencyKey(_ context.Context, digest string, uid, kid, gid int64) (*service.RHVideoTask, error) {
	if digest != fmt.Sprintf("%x", sha256.Sum256([]byte(videoOrder))) || uid != 1 || kid != 11 || gid != 33 {
		return nil, service.ErrRHVideoNotFound
	}
	return &service.RHVideoTask{ID: "rhv_7c2b2cbb-7cd8-4430-8d23-286e5a6eb627"}, nil
}

const videoOrder = "1234567890abcdef1234567890abcdef"
const videoTestBody = `{"model":"rh-seedance-2.0-mini","resolution":"480p","duration":4,"ratio":"16:9","generate_audio":false,"content":[{"type":"text","text":"Ocean at dawn"}]}`
const videoFrameBody = `{"model":"rh-seedance-2.0-mini","resolution":"480p","duration":4,"ratio":"16:9","generate_audio":false,"content":[{"type":"text","text":"Ocean at dawn"},{"type":"image_url","role":"first_frame","image_url":{"url":"https://cdn.example.com/first.png"}},{"type":"image_url","role":"last_frame","image_url":{"url":"https://cdn.example.com/last.png"}}]}`
const videoReferenceBody = `{"model":"rh-seedance-2.0-mini","resolution":"480p","duration":4,"ratio":"16:9","generate_audio":false,"content":[{"type":"text","text":"Ocean at dawn"},{"type":"image_url","role":"reference_image","image_url":{"url":"https://cdn.example.com/reference.png"}},{"type":"video_url","role":"reference_video","video_url":{"url":"https://cdn.example.com/reference.mp4"}},{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://cdn.example.com/reference.mp3"}}]}`

func TestLauncherVideoDeviceAndQuote(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{LauncherVideo: config.LauncherVideoConfig{GroupID: 33}}
	cfg.JWT.Secret = strings.Repeat("test-only-", 5)
	u := &service.User{ID: 1, Balance: 4, Status: service.StatusActive, TokenVersionResolved: true}
	g := &service.Group{ID: 33, Name: "Video", RateMultiplier: 1.5, Platform: service.PlatformOpenAI, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, AllowImageGeneration: true, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"rh-seedance-2.0-mini"}}}
	repo := &videoDeviceKeys{&imageDeviceKeys{device: service.LauncherGrant{KeyID: 39, UserID: 1, BillingKey: "aw-device:" + strings.Repeat("a", 64), ExpiresAt: time.Now().Add(time.Hour)}, key: service.APIKey{ID: 11, UserID: 1, User: u, GroupID: &g.ID, Group: g, Status: service.StatusActive}}}
	svc := service.NewAPIKeyService(repo, imageUsers{u: u}, imageGroups{g: g}, imageSubscriptions{}, nil, nil, cfg)
	h := ProvideAPIKeyHandler(svc, service.NewImageTaskService(nil))
	router := gin.New()
	router.GET("/status", h.LauncherStatus)
	router.POST("/video", h.LauncherVideo)
	router.POST("/quote", h.LauncherVideoQuote)
	router.POST("/read", h.LauncherVideoToken)
	router.POST("/logout", h.LauncherLogout)
	f := &launcherImageHTTPFixture{t: t, svc: svc, router: router, session: "awdev_" + strings.Repeat("b", 64)}
	rawQuote := func(body, idem string, code int) gjson.Result {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/quote", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+f.session)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", idem)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, code, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		for _, hidden := range []string{f.session, "Ocean at dawn", "aw-device:"} {
			require.NotContains(t, w.Body.String(), hidden)
		}
		return gjson.GetBytes(w.Body.Bytes(), "data")
	}
	quotePayload := func(body string) string {
		return strings.Replace(body, `"content":[{"type":"text","text":"Ocean at dawn"}]`, fmt.Sprintf(`"request_sha256":"%x"`, sha256.Sum256([]byte(body))), 1)
	}
	referenceQuotePayload := func(body string) string {
		quoted := strings.Replace(body, `"text":"Ocean at dawn"`, `"text":"quote"`, 1)
		return strings.TrimSuffix(quoted, "}") + fmt.Sprintf(`,"request_sha256":"%x"}`, sha256.Sum256([]byte(body)))
	}
	quote := func(body, idem string, code int) gjson.Result {
		t.Helper()
		return rawQuote(quotePayload(body), idem, code)
	}
	enabled := `{"enabled":true}`
	require.False(t, gjson.Get(f.call("/status", "", 200), "data.video").Exists())
	f.call("/video", enabled, 403)
	cfg.LauncherVideo.DeviceIDs = map[int64]struct{}{39: {}}
	require.True(t, gjson.Get(f.call("/status", "", 200), "data.video.available").Bool())
	require.Zero(t, repo.allocations)
	f.call("/read", "{}", 403)
	quote(videoTestBody, videoOrder, 403)
	f.call("/video", `{"enabled":true,"group_id":32}`, 400)
	f.call("/video", enabled, 200)
	require.False(t, repo.device.ImageEnabled)
	require.True(t, gjson.Get(f.call("/status", "", 200), "data.video.can_submit").Bool())
	for _, bad := range []string{
		strings.Replace(videoTestBody, "Ocean at dawn", strings.Repeat("山", 2001), 1),
		strings.Replace(videoTestBody, `"text":"Ocean at dawn"`, `"text":"Ocean at dawn","role":"first_frame"`, 1),
		strings.Replace(videoTestBody, `"duration":4`, `"duration":4,"duration":6`, 1),
		strings.Replace(videoTestBody, `"duration":4`, `"duration":3`, 1),
		strings.Replace(videoTestBody, `"duration":4`, `"duration":4,"hold_balance":0`, 1),
		strings.Replace(videoTestBody, `"duration":4`, `"duration":4,"callback_url":"https://example.org"`, 1),
		strings.Replace(videoTestBody, `"generate_audio":false,`, "", 1),
		strings.Replace(videoTestBody, `"type":"text"`, `"type":"image_url"`, 1),
		strings.Repeat(" ", 32768) + videoTestBody,
	} {
		quote(bad, videoOrder, 400)
	}
	quote(videoTestBody, "bad", 400)
	quote(strings.Replace(videoTestBody, "2.0-mini", "2.5", 1), videoOrder, 403)
	rawQuote(videoTestBody, videoOrder, 400)
	estimate := strings.Replace(quotePayload(videoTestBody), fmt.Sprintf("%x", sha256.Sum256([]byte(videoTestBody))), "", 1)
	require.False(t, rawQuote(estimate, videoOrder, 200).Get("token").Exists())
	rawQuote(strings.Replace(estimate, `"request_sha256":""`, `"request_sha256":"invalid"`, 1), videoOrder, 400)
	q := quote(videoTestBody, videoOrder, 200)
	require.Equal(t, 2.1, q.Get("hold_balance").Float())
	require.Equal(t, int64(39), q.Get("device_id").Int())
	tok := q.Get("token").String()
	require.True(t, strings.HasPrefix(tok, "awv1_"))
	require.LessOrEqual(t, len(tok), service.MaxAPIKeyCredentialBytes)
	const tasks = service.LauncherVideoTasks
	const lookup = tasks + "/" + service.LauncherVideoLookupPrefix + videoOrder
	denied := func(token, method, path string) {
		t.Helper()
		_, err := svc.GatewayCredential(ctx, token, method, path)
		require.Error(t, err)
	}
	denied(repo.key.Key, "POST", tasks)
	denied(tok, "GET", lookup)
	denied(tok, "POST", "/v1/responses")
	denied(tok, "POST", tasks+"/")
	k, err := svc.GatewayCredential(ctx, tok, "POST", tasks)
	require.NoError(t, err)
	require.True(t, k.CheckVideoQuote(videoOrder, []byte(videoTestBody)))
	mismatch := rawQuote(strings.Replace(quotePayload(videoTestBody), "16:9", "9:16", 1), videoOrder, 200)
	mismatchedKey, err := svc.GatewayCredential(ctx, mismatch.Get("token").String(), "POST", tasks)
	require.NoError(t, err)
	require.False(t, mismatchedKey.CheckVideoQuote(videoOrder, []byte(videoTestBody)))
	u.Balance = 12
	for _, body := range []string{videoFrameBody, videoReferenceBody} {
		q = rawQuote(referenceQuotePayload(body), videoOrder, 200)
		require.True(t, q.Get("token").Exists())
		key, err := svc.GatewayCredential(ctx, q.Get("token").String(), "POST", tasks)
		require.NoError(t, err)
		require.True(t, key.CheckVideoQuote(videoOrder, []byte(body)))
	}
	u.Balance = 4
	badReference := strings.Replace(videoFrameBody, `"role":"last_frame"`, `"role":"reference_image"`, 1)
	badReference = strings.Replace(badReference, `last.png`, `extra.png`, 1)
	rawQuote(referenceQuotePayload(badReference), videoOrder, 400)
	rawQuote(strings.Replace(referenceQuotePayload(videoFrameBody), `"text":"quote"`, `"text":"Ocean at dawn"`, 1), videoOrder, 400)
	rawQuote(strings.Replace(referenceQuotePayload(videoFrameBody), `"image_url":{"url":"https://cdn.example.com/first.png"}`, `"image_url":{"url":"https://cdn.example.com/first.png"},"extra":true`, 1), videoOrder, 400)

	require.False(t, k.CheckVideoQuote(strings.Repeat("f", 32), []byte(videoTestBody)))
	require.False(t, k.CheckVideoQuote(videoOrder, []byte(strings.Replace(videoTestBody, "dawn", "night", 1))))
	g.RateMultiplier = 2
	require.False(t, k.CheckVideoQuote(videoOrder, []byte(videoTestBody)))
	g.RateMultiplier = 1.5
	u.Balance = 0
	require.False(t, quote(videoTestBody, videoOrder, 200).Get("token").Exists())
	f.call("/video", `{"enabled":false}`, 200)
	denied(tok, "POST", tasks)
	access := gjson.Get(f.call("/read", "{}", 200), "data.token").String()
	denied(access, "POST", tasks)
	denied(access, "GET", tasks+"/rhv_request_x")
	denied(access, "GET", tasks+"/rhv_7c2b2cbb-7cd8-4430-8d23-286e5a6eb627/file")
	reader, err := svc.GatewayCredential(ctx, access, "GET", lookup)
	require.NoError(t, err)
	require.False(t, reader.CheckVideoQuote(videoOrder, []byte(videoTestBody)))
	runtime := service.NewRHVideoRuntime(&service.OpenAIGatewayService{}, videoRecoveryFixture{}, nil)
	task, err := runtime.Get(ctx, reader, service.LauncherVideoLookupPrefix+videoOrder)
	require.NoError(t, err)
	require.NotNil(t, task)
	_, err = runtime.Get(ctx, k, service.LauncherVideoLookupPrefix+videoOrder)
	require.ErrorIs(t, err, service.ErrRHVideoNotFound)
	_, err = svc.GatewayCredential(ctx, access, "GET", tasks+"/"+task.ID)
	require.NoError(t, err)
	f.call("/video", enabled, 200)
	require.Equal(t, 1, repo.allocations)
	denied(access, "GET", lookup)
	k, err = svc.GatewayCredential(ctx, tok, "POST", tasks)
	if err == nil {
		require.False(t, k.CheckVideoQuote(videoOrder, []byte(videoTestBody)))
	}
	fresh := gjson.Get(f.call("/read", "{}", 200), "data.token").String()
	f.call("/logout", "{}", 200)
	denied(fresh, "GET", lookup)
	f.call("/read", "{}", 401)
}

func TestLauncherVideoHeaders(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		expected    bool
	}{
		{"Authorization", "bEarER    awv1_x", true}, {"X-API-Key", "awv1_x", true}, {"X-Goog-Api-Key", "awv1_x", true}, {"Authorization", "Bearer other", false},
	} {
		h := http.Header{}
		h.Set(tc.name, tc.value)
		require.Equal(t, tc.expected, service.IsLauncherVideoRequest(h))
	}
}
