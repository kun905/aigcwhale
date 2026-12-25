package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type launcherClaim struct {
	owner  service.ImageTaskOwner
	req    service.LauncherImageRequest
	taskID string
}
type launcherTestLedger struct {
	mu     sync.Mutex
	claims []launcherClaim
}

func (l *launcherTestLedger) ClaimLauncherImageRequest(_ context.Context, owner service.ImageTaskOwner, req service.LauncherImageRequest, id string) (string, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, row := range l.claims {
		if row.owner == owner && row.req.ID == req.ID {
			if row.req.Digest != req.Digest {
				return "", false, service.ErrLauncherImageConflict
			}
			return row.taskID, false, nil
		}
	}
	l.claims = append(l.claims, launcherClaim{owner, req, id})
	return id, true, nil
}

func (l *launcherTestLedger) LookupLauncherImageRequest(_ context.Context, owner service.ImageTaskOwner, reqID string) (string, string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, row := range l.claims {
		if row.owner == owner && row.req.ID == reqID {
			return row.taskID, row.req.Digest, nil
		}
	}
	return "", "", service.ErrImageTaskNotFound
}

const (
	launcherGenerate = "/v1/images/generations/local"
	launcherEdit     = "/v1/images/edits/local"
	launcherTestPNG  = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGNgYGAAAAAEAAH2FzhVAAAAAElFTkSuQmCC"
	launcherExample  = `{"model":"gpt-image-2","prompt":"云朵","size":"auto","n":1}`
)

func launcherTaskRouter(t *testing.T, tasks *service.ImageTaskService, keyID int64, calls *atomic.Int64) *gin.Engine {
	t.Helper()
	h := &AsyncImageHandler{tasks: tasks, execute: func(platform string, c *gin.Context) {
		calls.Add(1)
		require.Equal(t, service.PlatformOpenAI, platform)
		require.Contains(t, []string{"/v1/images/generations", "/v1/images/edits"}, c.Request.URL.Path)
		require.Empty(t, c.GetHeader("Authorization"))
		require.Empty(t, c.GetHeader("Idempotency-Key"))
		body, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		require.NotEmpty(t, body)
		c.Header("Location", "https://private.invalid")
		c.JSON(http.StatusOK, gin.H{"data": []gin.H{{"b64_json": launcherTestPNG, "revised_prompt": "hidden"}}, "usage": "private"})
	}}
	return launcherImageRouter(h, keyID, true)
}

func launcherImageRouter(h *AsyncImageHandler, keyID int64, launcher bool) *gin.Engine {
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
			ID: keyID, UserID: 7, LauncherImage: launcher, LauncherImageModels: []string{"gpt-image-2"},
			Group: &service.Group{ID: 12, Platform: service.PlatformOpenAI, AllowImageGeneration: true},
		})
		c.Next()
	})
	router.POST(launcherGenerate, h.SubmitLocal)
	router.POST(launcherEdit, h.SubmitLocal)
	return router
}

func launcherPost(router http.Handler, path, id, contentType string, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	r.Header.Set("Authorization", "Bearer awi1_fixture")
	if id != "" {
		r.Header.Set("Idempotency-Key", id)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

func TestLauncherImageConcurrentReplayAndRestart(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ledger := &launcherTestLedger{}
	newTasks := func() *service.ImageTaskService {
		return service.NewImageTaskService(nil).WithLauncherRequests(ledger)
	}
	var calls atomic.Int64
	router := launcherTaskRouter(t, newTasks(), 9, &calls)
	id := uuid.NewString()
	var wg sync.WaitGroup
	var responses [12]*httptest.ResponseRecorder
	for i := range responses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			responses[i] = launcherPost(router, launcherGenerate, id, "application/json", []byte(launcherExample))
		}()
	}
	wg.Wait()
	var delivered int
	for _, w := range responses {
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.Empty(t, w.Header().Get("Location"))
		if w.Code == http.StatusOK {
			delivered++
			require.JSONEq(t, "{\"data\":[{\"b64_json\":\""+launcherTestPNG+"\"}]}", w.Body.String())
		} else {
			require.Equal(t, http.StatusConflict, w.Code)
			require.Contains(t, w.Body.String(), "IMAGE_REQUEST_REPLAY")
		}
	}
	require.Equal(t, 1, delivered)
	require.Len(t, ledger.claims, 1)
	require.Len(t, ledger.claims[0].req.Digest, 64)
	restarted := launcherTaskRouter(t, newTasks(), 9, &calls)
	changed := strings.Replace(launcherExample, "云朵", "月亮", 1)
	w := launcherPost(restarted, launcherGenerate, id, "application/json", []byte(changed))
	require.Equal(t, http.StatusConflict, w.Code)
	require.Contains(t, w.Body.String(), "IMAGE_REQUEST_CONFLICT")
	require.Equal(t, http.StatusConflict, launcherPost(restarted, launcherGenerate, id, "application/json", []byte(launcherExample)).Code)
	require.Equal(t, int64(1), calls.Load())
	other := launcherTaskRouter(t, newTasks(), 10, &calls)
	require.Equal(t, http.StatusOK, launcherPost(other, launcherGenerate, id, "application/json", []byte(launcherExample)).Code)
	require.Equal(t, int64(2), calls.Load())
}

func TestLauncherImageRejectsUnexpectedFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tasks := service.NewImageTaskService(nil)
	var calls atomic.Int64
	router := launcherTaskRouter(t, tasks, 9, &calls)
	id := uuid.NewString()
	require.Equal(t, http.StatusServiceUnavailable, launcherPost(router, launcherGenerate, id, "application/json", []byte(launcherExample)).Code)
	tasks.WithLauncherRequests(&launcherTestLedger{})
	require.Equal(t, http.StatusRequestEntityTooLarge, launcherPost(router, launcherGenerate, id, "application/json", make([]byte, (64<<10)+1)).Code)
	for _, invalid := range []string{"", "not-a-uuid", uuid.Nil.String(), strings.ToUpper("abcdef12-abcd-1234-abcd-123456abcdef")} {
		require.Equal(t, http.StatusBadRequest, launcherPost(router, launcherGenerate, invalid, "application/json", []byte(launcherExample)).Code)
	}
	require.Equal(t, http.StatusBadRequest, launcherPost(router, launcherGenerate+"?format=url", id, "application/json", []byte(launcherExample)).Code)
	for _, body := range []string{
		"{\"model\":\"gpt-image-2\",\"prompt\":\"cat\",\"response_format\":\"url\"}",
		"{\"model\":\"gpt-image-2\",\"prompt\":\"cat\",\"response_format\":\"b64_json\"}",
		`{"model":"gpt-image-2"}`, `{"prompt":"cat"}`, `{"model":"gpt-image-2","prompt":"  "}`,
		`{"model":"gpt-image-2","prompt":"cat","n":2}`,
		`{"model":"gpt-image-2","prompt":"cat","n":"1"}`,
		`{"model":"gpt-image-2","prompt":"cat","size":"8192x8192"}`,
		`{"model":"gpt-image-2","prompt":"cat","image":"https://example.invalid"}`,
		`{"model":"gpt-image-2","prompt":"cat","input_image_url":"https://example.invalid"}`,
		`{"model":"gpt-image-2","model":"gpt-image-2","prompt":"cat"}`,
		`{"model":"gpt-image-2","prompt":"cat","stream":true}`,
		strings.Replace(launcherExample, "云朵", strings.Repeat("x", 4001), 1),
	} {
		require.Equal(t, http.StatusBadRequest, launcherPost(router, launcherGenerate, id, "application/json", []byte(body)).Code)
	}
	forbidden := strings.Replace(launcherExample, "gpt-image-2", "gpt-image-2.5-flare", 1)
	require.Equal(t, http.StatusForbidden, launcherPost(router, launcherGenerate, id, "application/json", []byte(forbidden)).Code)
	require.Equal(t, http.StatusBadRequest, launcherPost(router, launcherEdit, id, "application/json", []byte(launcherExample)).Code)
	require.Equal(t, int64(0), calls.Load())
}

func TestLauncherImageMultipartDigest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tasks := service.NewImageTaskService(nil).WithLauncherRequests(&launcherTestLedger{})
	var calls atomic.Int64
	router := launcherTaskRouter(t, tasks, 9, &calls)
	id := uuid.NewString()
	png, err := base64.StdEncoding.DecodeString(launcherTestPNG)
	require.NoError(t, err)
	send := func(name string, data []byte, n int) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		require.NoError(t, w.WriteField("model", "gpt-image-2"))
		require.NoError(t, w.WriteField("prompt", "edit cloud"))
		for range n {
			f, err := w.CreateFormFile("image", name)
			require.NoError(t, err)
			_, err = f.Write(data)
			require.NoError(t, err)
		}
		require.NoError(t, w.Close())
		return launcherPost(router, launcherEdit, id, w.FormDataContentType(), buf.Bytes())
	}
	require.Equal(t, http.StatusBadRequest, send("invalid.png", []byte("not an image"), 1).Code)
	require.Equal(t, http.StatusBadRequest, send("none.png", nil, 0).Code)
	require.Equal(t, http.StatusBadRequest, send("duplicate.png", png, 2).Code)
	first := send("first.png", png, 1)
	second := send("new-name.png", png, 1)
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	require.Equal(t, http.StatusConflict, second.Code)
	require.Contains(t, second.Body.String(), "IMAGE_REQUEST_REPLAY")
	require.Equal(t, http.StatusConflict, send("different.png", append(png, 1), 1).Code)
	require.Equal(t, int64(1), calls.Load())
}

func TestLauncherLocalImageRejectsExternalOrMalformedResult(t *testing.T) {
	var fetched atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fetched.Add(1) }))
	defer server.Close()
	for _, test := range []struct {
		status int
		data   any
		want   int
	}{
		{200, []gin.H{{"url": server.URL + "/private"}}, 502},
		{200, []gin.H{{"b64_json": "YWJj"}}, 502},
		{200, []gin.H{{"b64_json": launcherTestPNG}, {"b64_json": launcherTestPNG}}, 502},
		{200, nil, 502},
		{403, []gin.H{{"b64_json": launcherTestPNG}}, 403},
		{429, nil, 429},
	} {
		ledger := &launcherTestLedger{}
		h := &AsyncImageHandler{tasks: service.NewImageTaskService(nil).WithLauncherRequests(ledger), execute: func(_ string, c *gin.Context) {
			c.Header("Set-Cookie", "private")
			c.JSON(test.status, gin.H{"data": test.data, "message": "private"})
		}}
		id := uuid.NewString()
		send := func(device bool) *httptest.ResponseRecorder {
			return launcherPost(launcherImageRouter(h, 9, device), launcherGenerate, id, "application/json", []byte(launcherExample))
		}
		require.Equal(t, http.StatusForbidden, send(false).Code)
		require.Empty(t, ledger.claims)
		w := send(true)
		require.Equal(t, test.want, w.Code)
		require.Empty(t, w.Header().Get("Set-Cookie"))
		require.NotContains(t, w.Body.String(), "private")
		require.NotContains(t, w.Body.String(), launcherTestPNG)
		require.Equal(t, http.StatusConflict, send(true).Code)
	}
	require.Zero(t, fetched.Load())
}

func TestLauncherImageDisablesOpsBodyCaptureBeforeAuth(t *testing.T) {
	router := gin.New()
	router.Use(OpsErrorLoggerMiddleware(nil))
	for _, path := range []string{launcherGenerate, launcherEdit, "/v1/images/generations/async"} {
		router.POST(path, func(c *gin.Context) {
			_, captures := c.Writer.(*opsCaptureWriter)
			require.Equal(t, path == "/v1/images/generations/async", captures)
			c.AbortWithStatus(http.StatusUnauthorized)
		})
		require.Equal(t, http.StatusUnauthorized, launcherPost(router, path, "", "application/json", nil).Code)
	}
}

func TestLauncherImageBillingRequiresUsableResult(t *testing.T) {
	for _, tc := range []struct {
		name     string
		body     string
		status   int
		wantCost int64
	}{
		{"png", `{"data":[{"b64_json":"` + launcherTestPNG + `"}]}`, 200, 1},
		{"inline data URI", `{"data":[{"url":"data:image/png;base64,` + launcherTestPNG + `"}]}`, 200, 1},
		{"external URL only", `{"data":[{"url":"https://cdn.example.invalid/private"}]}`, 200, 0},
		{"truncated png", `{"data":[{"b64_json":"` + launcherTestPNG[:60] + `"}]}`, 200, 0},
		{"invalid json", `{"data":[`, 200, 0},
		{"unexpected status", `{"data":[{"b64_json":"` + launcherTestPNG + `"}]}`, 502, 0},
		{"multiple", `{"data":[{"b64_json":"` + launcherTestPNG + `"},{"b64_json":"` + launcherTestPNG + `"}]}`, 200, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ledger := &launcherTestLedger{}
			var submissions, charges atomic.Int64
			gw := new(OpenAIGatewayHandler)
			h := &AsyncImageHandler{tasks: service.NewImageTaskService(nil).WithLauncherRequests(ledger), execute: func(_ string, c *gin.Context) {
				submissions.Add(1)
				c.Data(tc.status, "application/json", []byte(tc.body))
				key, ok := middleware.GetAPIKeyFromContext(c)
				require.True(t, ok)
				gw.submitImageUsage(c, key, func(context.Context) { charges.Add(1) })
				require.Zero(t, charges.Load(), "billing before the outer response was validated")
			}}
			router := launcherImageRouter(h, 9, true)
			id := uuid.NewString()
			send := func() *httptest.ResponseRecorder {
				return launcherPost(router, launcherGenerate, id, "application/json", []byte(launcherExample))
			}
			w := send()
			if tc.wantCost == 1 {
				require.Equal(t, 200, w.Code)
				require.JSONEq(t, `{"data":[{"b64_json":"`+launcherTestPNG+`"}]}`, w.Body.String())
			} else {
				require.Equal(t, 502, w.Code)
				require.NotContains(t, w.Body.String(), "private")
			}
			require.Equal(t, tc.wantCost, charges.Load())
			require.Equal(t, http.StatusConflict, send().Code)
			require.EqualValues(t, 1, submissions.Load())
			require.Equal(t, tc.wantCost, charges.Load())
		})
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	charged := false
	new(OpenAIGatewayHandler).submitImageUsage(c, &service.APIKey{}, func(context.Context) { charged = true })
	require.True(t, charged, "ordinary API billing must not depend on launcher validation")
}

type launcherWiredRepo struct {
	service.APIKeyRepository
	*launcherTestLedger
}

func TestLauncherLocalImageWiringWithoutStorage(t *testing.T) {
	keys := &launcherWiredRepo{launcherTestLedger: &launcherTestLedger{}}
	tasks := service.ProvideImageTaskService(nil, nil, keys)
	h := NewAsyncImageHandler(tasks, nil)
	require.False(t, h.enabled())
	require.False(t, h.pollable())
	require.True(t, h.tasks.LauncherImagesReady())
	require.True(t, ProvideAPIKeyHandler(nil, tasks).imageTasks.LauncherImagesReady())
	var calls atomic.Int64
	router := launcherTaskRouter(t, tasks, 9, &calls)
	w := launcherPost(router, launcherGenerate, uuid.NewString(), "application/json", []byte(launcherExample))
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, int64(1), calls.Load())
	require.Len(t, keys.claims, 1)
}

type unavailableLauncherLedger struct{ *launcherTestLedger }

func (unavailableLauncherLedger) ClaimLauncherImageRequest(context.Context, service.ImageTaskOwner, service.LauncherImageRequest, string) (string, bool, error) {
	return "", false, errors.New("private database error")
}

func TestLauncherImageLedgerFailurePreventsExecution(t *testing.T) {
	var calls atomic.Int64
	tasks := service.NewImageTaskService(nil).WithLauncherRequests(unavailableLauncherLedger{})
	w := launcherPost(launcherTaskRouter(t, tasks, 9, &calls), launcherGenerate, uuid.NewString(), "application/json", []byte(launcherExample))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.NotContains(t, w.Body.String(), "private")
	require.Zero(t, calls.Load())
}

func TestLauncherImageResponseLimit(t *testing.T) {
	var capture launcherImageCapture
	_, err := capture.Write(make([]byte, launcherMaxResponseBytes+1))
	require.NoError(t, err)
	require.True(t, capture.overflow)
	require.Zero(t, capture.buf.Len())
	_, err = capture.Write([]byte("late data"))
	require.NoError(t, err)
	require.Zero(t, capture.buf.Len())
}
