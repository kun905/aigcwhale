package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

type launcherTestStorage struct{}

func (launcherTestStorage) Save(context.Context, string, string, []byte) (string, error) {
	return "https://example.invalid/fixture.png", nil
}

func (l *launcherTestLedger) ClaimLauncherImageRequest(_ context.Context, owner service.ImageTaskOwner, req service.LauncherImageRequest, id string, save func() error) (string, bool, error) {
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
	if err := save(); err != nil {
		return "", false, err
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
	launcherGenerate = "/v1/images/generations/async"
	launcherEdit     = "/v1/images/edits/async"
	launcherTask     = "/v1/images/tasks/"
	launcherExample  = `{"model":"gpt-image-2","prompt":"云朵","size":"auto","n":1}`
)

func launcherTaskRouter(t *testing.T, tasks *service.ImageTaskService, keyID int64, calls *atomic.Int64) *gin.Engine {
	t.Helper()
	h := &AsyncImageHandler{tasks: tasks, execute: func(_ string, c *gin.Context) {
		calls.Add(1)
		c.JSON(http.StatusOK, gin.H{"data": []gin.H{{"b64_json": "YWJj"}}})
	}}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
			ID: keyID, UserID: 7, LauncherImage: true, LauncherImageModels: []string{"gpt-image-2"},
			Group: &service.Group{ID: 12, Platform: service.PlatformOpenAI, AllowImageGeneration: true},
		})
		c.Next()
	})
	router.POST(launcherGenerate, h.Submit)
	router.POST(launcherEdit, h.Submit)
	router.GET(launcherTask+":task_id", h.Get)
	return router
}

func launcherPost(router http.Handler, path, id, contentType string, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	if id != "" {
		r.Header.Set("Idempotency-Key", id)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

func launcherPoll(router http.Handler, id string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, launcherTask+id, nil))
	return w
}

func TestLauncherImageReplayAndRecovery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &asyncImageMemoryStore{tasks: make(map[string]*service.ImageTaskRecord)}
	ledger := &launcherTestLedger{}
	newTasks := func() *service.ImageTaskService {
		uploader := service.NewImageResultUploader(launcherTestStorage{}, "images/", 0, nil)
		return service.NewImageTaskServiceWithUploader(store, uploader, time.Hour, time.Minute).WithLauncherRequests(ledger)
	}
	var calls atomic.Int64
	router := launcherTaskRouter(t, newTasks(), 9, &calls)
	requestID := uuid.NewString()
	var responses [12]*httptest.ResponseRecorder
	var wg sync.WaitGroup
	for i := range responses {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			responses[i] = launcherPost(router, launcherGenerate, requestID, "application/json", []byte(launcherExample))
		}(i)
	}
	wg.Wait()
	var accepted service.ImageTask
	require.NoError(t, json.Unmarshal(responses[0].Body.Bytes(), &accepted))
	require.NotEmpty(t, accepted.TaskID)
	for _, w := range responses {
		require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
		require.Equal(t, launcherTask+accepted.TaskID, w.Header().Get("Location"))
	}

	// A new service instance can recover the original result after losing the 202.
	restarted := launcherTaskRouter(t, newTasks(), 9, &calls)
	require.Eventually(t, func() bool {
		got := launcherPoll(restarted, "req_"+requestID)
		return got.Code == http.StatusOK && strings.Contains(got.Body.String(), "fixture.png")
	}, time.Second, 5*time.Millisecond)
	require.Equal(t, launcherPoll(restarted, accepted.TaskID).Body.String(), launcherPoll(restarted, "req_"+requestID).Body.String())
	other := launcherTaskRouter(t, newTasks(), 10, &calls)
	require.Equal(t, http.StatusNotFound, launcherPoll(other, "req_"+requestID).Code)
	require.Equal(t, http.StatusNotFound, launcherPoll(other, accepted.TaskID).Code)
	require.Equal(t, http.StatusNotFound, launcherPoll(restarted, "req_invalid").Code)
	replay := launcherPost(restarted, launcherGenerate, requestID, "application/json", []byte(`{"prompt":"云朵", "size":"auto", "model":"gpt-image-2"}`))
	require.Equal(t, http.StatusAccepted, replay.Code)
	require.Equal(t, launcherTask+accepted.TaskID, replay.Header().Get("Location"))
	changed := strings.Replace(launcherExample, "云朵", "月亮", 1)
	require.Equal(t, http.StatusConflict, launcherPost(restarted, launcherGenerate, requestID, "application/json", []byte(changed)).Code)

	store.mu.Lock()
	delete(store.tasks, accepted.TaskID)
	store.mu.Unlock()
	require.Equal(t, http.StatusGone, launcherPoll(restarted, "req_"+requestID).Code)
	require.Equal(t, http.StatusGone, launcherPost(restarted, launcherGenerate, requestID, "application/json", []byte(launcherExample)).Code)
	require.Equal(t, int64(1), calls.Load())
}

func TestLauncherImageRejectsUnexpectedFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &asyncImageMemoryStore{tasks: make(map[string]*service.ImageTaskRecord)}
	tasks := service.NewImageTaskServiceWithUploader(store, nil, time.Hour, time.Minute)
	var calls atomic.Int64
	router := launcherTaskRouter(t, tasks, 9, &calls)
	id := uuid.NewString()
	require.Equal(t, http.StatusServiceUnavailable, launcherPost(router, launcherGenerate, id, "application/json", []byte(launcherExample)).Code)
	tasks.WithLauncherRequests(&launcherTestLedger{})
	require.Equal(t, http.StatusRequestEntityTooLarge, launcherPost(router, launcherGenerate, id, "application/json", make([]byte, (64<<10)+1)).Code)
	for _, invalid := range []string{"", "not-a-uuid", uuid.Nil.String(), strings.ToUpper("abcdef12-abcd-1234-abcd-123456abcdef")} {
		require.Equal(t, http.StatusBadRequest, launcherPost(router, launcherGenerate, invalid, "application/json", []byte(launcherExample)).Code)
	}
	for _, body := range []string{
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
	store := &asyncImageMemoryStore{tasks: make(map[string]*service.ImageTaskRecord)}
	uploader := service.NewImageResultUploader(launcherTestStorage{}, "images/", 0, nil)
	tasks := service.NewImageTaskServiceWithUploader(store, uploader, time.Hour, time.Minute).WithLauncherRequests(&launcherTestLedger{})
	var calls atomic.Int64
	router := launcherTaskRouter(t, tasks, 9, &calls)
	id := uuid.NewString()
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+Xn4kAAAAASUVORK5CYII=")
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
	require.Equal(t, http.StatusAccepted, first.Code, first.Body.String())
	require.Equal(t, http.StatusAccepted, second.Code)
	require.Equal(t, first.Header().Get("Location"), second.Header().Get("Location"))
	require.Equal(t, http.StatusConflict, send("different.png", append(png, 1), 1).Code)
	require.Eventually(t, func() bool { return calls.Load() == 1 }, time.Second, 5*time.Millisecond)
}
