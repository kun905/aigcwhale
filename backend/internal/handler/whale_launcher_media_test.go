//go:build unit

package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const mediaPath = "/api/v1/launcher/video-material"
const uploadPath = "/api/v1/launcher/video-upload?kind="

func newLauncherMediaFixture(t *testing.T, enabled bool) *launcherImageHTTPFixture {
	t.Helper()
	cfg := &config.Config{LauncherVideo: config.LauncherVideoConfig{GroupID: 33, AllDevices: true, UploadEnabled: enabled, UploadAllDevices: true, UploadDir: filepath.Join(t.TempDir(), "media")}}
	cfg.JWT.Secret = strings.Repeat("test-only-", 5)
	u := &service.User{ID: 1, Balance: 100, Status: service.StatusActive, TokenVersionResolved: true}
	g := &service.Group{ID: 33, Name: "Video", RateMultiplier: 1.5, Platform: service.PlatformOpenAI, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, AllowImageGeneration: true, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"rh-seedance-2.0-mini"}}}
	repo := &videoDeviceKeys{&imageDeviceKeys{device: service.LauncherGrant{KeyID: 39, UserID: 1, BillingKey: "aw-device:" + strings.Repeat("a", 64), ExpiresAt: time.Now().Add(time.Hour)}, key: service.APIKey{ID: 11, UserID: 1, User: u, GroupID: &g.ID, Group: g, Status: service.StatusActive}}}
	svc := service.NewAPIKeyService(repo, imageUsers{u: u}, imageGroups{g: g}, imageSubscriptions{}, nil, nil, cfg)
	t.Cleanup(svc.StopLauncherMedia)
	h := ProvideAPIKeyHandler(svc, service.NewImageTaskService(nil))
	r := gin.New()
	r.GET("/status", h.LauncherStatus)
	r.POST("/video", h.LauncherVideo)
	r.POST("/quote", h.LauncherVideoQuote)
	r.POST("/api/v1/launcher/video-upload", h.LauncherVideoUpload)
	r.DELETE(mediaPath, h.LauncherVideoMaterialDelete)
	r.GET(mediaPath, h.LauncherVideoMaterial)
	r.HEAD(mediaPath, h.LauncherVideoMaterial)
	return &launcherImageHTTPFixture{t: t, svc: svc, cfg: cfg, keys: repo.imageDeviceKeys, router: r, session: "awdev_" + strings.Repeat("b", 64)}
}

func mediaHTTP(f *launcherImageHTTPFixture, r *http.Request, expected int) *httptest.ResponseRecorder {
	f.t.Helper()
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, r)
	require.Equal(f.t, expected, w.Code)
	require.Contains(f.t, w.Header().Get("Cache-Control"), "no-store")
	if expected >= 400 {
		require.NotContains(f.t, w.Body.String(), f.session)
		require.NotContains(f.t, w.Body.String(), "?token=")
	}
	return w
}
func mediaRequest(f *launcherImageHTTPFixture, method, target, mime string, data []byte) *http.Request {
	r := httptest.NewRequest(method, target, bytes.NewReader(data))
	if method == http.MethodPost || method == http.MethodDelete {
		r.Header.Set("Authorization", "Bearer "+f.session)
	}
	if mime != "" {
		r.Header.Set("Content-Type", mime)
	}
	return r
}
func uploadFixture(f *launcherImageHTTPFixture, kind, mime string, data []byte) string {
	f.t.Helper()
	r := mediaRequest(f, "POST", uploadPath+kind, mime, data)
	// The URL must not be built from untrusted host or proxy headers.
	r.Host = "untrusted.test"
	r.Header.Set("X-Forwarded-Host", "untrusted.test")
	w := mediaHTTP(f, r, 200)
	receipt := gjson.GetBytes(w.Body.Bytes(), "data")
	require.Equal(f.t, fmt.Sprintf("%x", sha256.Sum256(data)), receipt.Get("sha256").String())
	require.InDelta(f.t, time.Now().Add(30*time.Minute).Unix(), receipt.Get("expires_at").Int(), 3)
	link := receipt.Get("url").String()
	require.Regexp(f.t, `^https://sub\.aigcwhale\.top/api/v1/launcher/video-material\?token=[0-9a-f]{64}$`, link)
	href := strings.TrimPrefix(link, "https://sub.aigcwhale.top")
	get := mediaHTTP(f, mediaRequest(f, "GET", href, "", nil), 200)
	require.Equal(f.t, mime, get.Header().Get("Content-Type"))
	require.Equal(f.t, "nosniff", get.Header().Get("X-Content-Type-Options"))
	require.True(f.t, bytes.Equal(data, get.Body.Bytes()))
	head := mediaHTTP(f, mediaRequest(f, "HEAD", href, "", nil), 200)
	require.Empty(f.t, head.Body.Bytes())
	require.Equal(f.t, fmt.Sprint(len(data)), head.Header().Get("Content-Length"))
	partial := mediaRequest(f, "GET", href, "", nil)
	partial.Header.Set("Range", "bytes=1-5")
	require.Equal(f.t, data[1:6], mediaHTTP(f, partial, 206).Body.Bytes())
	return link
}
func mediaQuote(f *launcherImageHTTPFixture, body string, expected int) string {
	f.t.Helper()
	quoted := strings.Replace(body, `"text":"Ocean at dawn"`, `"text":"quote"`, 1)
	data := strings.TrimSuffix(quoted, "}") + fmt.Sprintf(`,"request_sha256":"%x"}`, sha256.Sum256([]byte(body)))
	req := mediaRequest(f, "POST", "/quote", "application/json", []byte(data))
	req.Header.Set("Idempotency-Key", videoOrder)
	w := mediaHTTP(f, req, expected)
	require.NotContains(f.t, w.Body.String(), mediaPath)
	return gjson.GetBytes(w.Body.Bytes(), "data.token").String()
}
func mediaTestPNG(t *testing.T) []byte {
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, 4, 4))))
	return buf.Bytes()
}

type revokeUploadScopeReader struct {
	io.Reader
	cfg *config.LauncherVideoConfig
}

func (r revokeUploadScopeReader) Read(p []byte) (int, error) {
	r.cfg.UploadDeviceIDs = nil
	return r.Reader.Read(p)
}

func TestLauncherMediaDeviceScope(t *testing.T) {
	f := newLauncherMediaFixture(t, true)
	f.call("/video", `{"enabled":true}`, 200)
	cfg := &f.cfg.LauncherVideo
	cfg.UploadAllDevices = false
	data := mediaTestPNG(t)
	upload := func() *http.Request { return mediaRequest(f, "POST", uploadPath+"image", "image/png", data) }
	for _, ids := range []map[int64]struct{}{nil, {40: {}}} {
		cfg.UploadDeviceIDs = ids
		status := gjson.Get(f.call("/status", "", 200), "data.video")
		require.True(t, status.Get("can_submit").Bool())
		require.True(t, status.Get("can_poll").Bool())
		require.Equal(t, "url-v1", status.Get("reference_mode").String())
		require.False(t, status.Get("upload_mode").Exists())
		mediaHTTP(f, upload(), 403)
		require.NotEmpty(t, mediaQuote(f, videoTestBody, 200))
		require.NotEmpty(t, mediaQuote(f, videoReferenceBody, 200))
	}
	cfg.UploadDeviceIDs = map[int64]struct{}{39: {}}
	require.Equal(t, "local-v1", gjson.Get(f.call("/status", "", 200), "data.video.upload_mode").String())
	r := upload()
	r.Body = io.NopCloser(revokeUploadScopeReader{r.Body, cfg})
	mediaHTTP(f, r, 403)
	files, err := os.ReadDir(cfg.UploadDir)
	require.NoError(t, err)
	require.Empty(t, files)
	cfg.UploadDeviceIDs = map[int64]struct{}{39: {}, 40: {}}
	link := uploadFixture(f, "image", "image/png", data)
	body := strings.Replace(videoFrameBody, "https://cdn.example.com/first.png", link, 1)
	token := mediaQuote(f, body, 200)
	cfg.UploadDeviceIDs = nil
	mediaQuote(f, body, 400)
	key, err := f.svc.GatewayCredential(context.Background(), token, "POST", service.LauncherVideoTasks)
	require.NoError(t, err)
	require.False(t, key.CheckVideoQuote(videoOrder, []byte(body)))
	path := strings.TrimPrefix(link, "https://sub.aigcwhale.top")
	mediaHTTP(f, mediaRequest(f, "GET", path, "", nil), 200)
	mediaHTTP(f, mediaRequest(f, "DELETE", path, "", nil), 200)
	cfg.UploadAllDevices = true
	cfg.AllDevices = false
	mediaHTTP(f, upload(), 403)
}

func TestLauncherMediaAccess(t *testing.T) {
	data := mediaTestPNG(t)
	off := newLauncherMediaFixture(t, false)
	off.call("/video", `{"enabled":true}`, 200)
	require.False(t, gjson.Get(off.call("/status", "", 200), "data.video.upload_mode").Exists())
	mediaHTTP(off, mediaRequest(off, "POST", uploadPath+"image", "image/png", data), 503)
	f := newLauncherMediaFixture(t, true)
	require.False(t, gjson.Get(f.call("/status", "", 200), "data.video.upload_mode").Exists())
	mediaHTTP(f, mediaRequest(f, "POST", uploadPath+"image", "image/png", data), 403)
	f.call("/video", `{"enabled":true}`, 200)
	require.Equal(t, "local-v1", gjson.Get(f.call("/status", "", 200), "data.video.upload_mode").String())
	require.Equal(t, "url-v1", gjson.Get(f.call("/status", "", 200), "data.video.reference_mode").String())
	newUpload := func() *http.Request { return mediaRequest(f, "POST", uploadPath+"image", "image/png", data) }
	for _, bad := range []func(*http.Request){
		func(r *http.Request) { r.ContentLength = -1 },
		func(r *http.Request) { r.ContentLength = 0 },
		func(r *http.Request) { r.ContentLength++ },
		func(r *http.Request) { r.ContentLength-- },
		func(r *http.Request) { r.ContentLength = (10 << 20) + 1 },
		func(r *http.Request) { r.Header.Add("Content-Type", "image/png") },
		func(r *http.Request) { r.Header.Set("Content-Type", "image/jpeg") },
		func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") },
		func(r *http.Request) { r.URL.RawQuery = "kind=video" },
		func(r *http.Request) { r.URL.RawQuery = "kind=image&kind=image" },
	} {
		r := newUpload()
		bad(r)
		mediaHTTP(f, r, 400)
	}
	r := newUpload()
	r.Header.Del("Authorization")
	mediaHTTP(f, r, 401)
	r = newUpload()
	r.Header.Set("Authorization", "Bearer invalid")
	mediaHTTP(f, r, 401)
	f.keys.key.User.Balance = 0
	mediaHTTP(f, newUpload(), 403)
	f.keys.key.User.Balance = 100
	link := uploadFixture(f, "image", "image/png", data)
	path := strings.TrimPrefix(link, "https://sub.aigcwhale.top")
	body := strings.Replace(videoFrameBody, "https://cdn.example.com/first.png", link, 1)
	token := mediaQuote(f, body, 200)
	key, err := f.svc.GatewayCredential(context.Background(), token, "POST", service.LauncherVideoTasks)
	require.NoError(t, err)
	require.True(t, key.CheckVideoQuote(videoOrder, []byte(body)))
	// The quote endpoint must use the same 32 KiB cap as the video gateway.
	// A pair of long external signed URLs could exceed the old 4 KiB limit.
	longBody := strings.Replace(body, "last.png", "last.png?ref="+strings.Repeat("a", 3850), 1)
	require.Greater(t, len(longBody), 4096)
	require.NotEmpty(t, mediaQuote(f, longBody, 200))
	mediaQuote(f, strings.Replace(videoReferenceBody, "https://cdn.example.com/reference.mp4", link, 1), 400)
	mediaHTTP(f, mediaRequest(f, "GET", path+"&x=1", "", nil), 404)
	f.keys.device.KeyID = 42
	mediaHTTP(f, mediaRequest(f, "DELETE", path, "", nil), 403)
	mediaQuote(f, body, 400)
	f.keys.device.KeyID = 39
	unauthorized := mediaRequest(f, "DELETE", path, "", nil)
	unauthorized.Header.Del("Authorization")
	mediaHTTP(f, unauthorized, 401)
	mediaHTTP(f, mediaRequest(f, "GET", path, "", nil), 200)
	f.call("/video", `{"enabled":false}`, 200)
	mediaHTTP(f, mediaRequest(f, "DELETE", path, "", nil), 200)
	mediaHTTP(f, mediaRequest(f, "DELETE", path, "", nil), 200)
	mediaHTTP(f, mediaRequest(f, "GET", path, "", nil), 404)
	require.False(t, key.CheckVideoQuote(videoOrder, []byte(body)))
	files, err := os.ReadDir(f.cfg.LauncherVideo.UploadDir)
	require.NoError(t, err)
	require.Empty(t, files)
}

// Optional real files, supplied as a local directory. All traffic goes through
// httptest; no gateway call, external upload or paid task is possible here.
func TestLauncherMediaLocalSamples(t *testing.T) {
	dir := os.Getenv("AIWHALE_VIDEO_SAMPLE_DIR")
	if dir == "" {
		t.Skip("set AIWHALE_VIDEO_SAMPLE_DIR to the local sample directory")
	}
	f := newLauncherMediaFixture(t, true)
	f.call("/video", `{"enabled":true}`, 200)
	body := videoReferenceBody
	var links []string
	for _, sample := range []struct{ name, kind, mime, ext string }{
		{"dog.jpg", "image", "image/jpeg", "png"},
		{"flower.mp4", "video", "video/mp4", "mp4"},
		{"bark2.wav", "audio", "audio/wav", "mp3"},
	} {
		data, err := os.ReadFile(filepath.Join(dir, sample.name))
		require.NoError(t, err)
		link := uploadFixture(f, sample.kind, sample.mime, data)
		links = append(links, link)
		body = strings.Replace(body, "https://cdn.example.com/reference."+sample.ext, link, 1)
	}
	token := mediaQuote(f, body, 200)
	key, err := f.svc.GatewayCredential(context.Background(), token, "POST", service.LauncherVideoTasks)
	require.NoError(t, err)
	require.True(t, key.CheckVideoQuote(videoOrder, []byte(body)))
	for _, link := range links {
		path := strings.TrimPrefix(link, "https://sub.aigcwhale.top")
		mediaHTTP(f, mediaRequest(f, "DELETE", path, "", nil), 200)
		mediaHTTP(f, mediaRequest(f, "GET", path, "", nil), 404)
	}
	mediaQuote(f, body, 400)
}
