//go:build unit

package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type rhHandlerStore struct {
	service.RHVideoStore
	task *service.RHVideoTask
}

func (s *rhHandlerStore) Reserve(_ context.Context, t *service.RHVideoTask, _, _ int) (*service.RHVideoTask, bool, error) {
	if s.task != nil {
		return nil, false, service.ErrRHVideoConflict
	}
	s.task = t
	t.Status = "submitting"
	t.CreatedAt = time.Now()
	return t, true, nil
}
func (s *rhHandlerStore) Submitted(_ context.Context, id, upstream string, _ time.Time) error {
	if s.task.ID != id {
		return service.ErrRHVideoNotFound
	}
	s.task.UpstreamID = upstream
	s.task.Status = "running"
	return nil
}
func (s *rhHandlerStore) Get(_ context.Context, id string, u, k, g int64) (*service.RHVideoTask, error) {
	t := s.task
	if t == nil || t.ID != id || u != t.UserID || k != t.APIKeyID || g != t.GroupID {
		return nil, service.ErrRHVideoNotFound
	}
	return t, nil
}
func (s *rhHandlerStore) GetByIdempotencyKey(ctx context.Context, idem string, u, k, g int64) (*service.RHVideoTask, error) {
	if s.task == nil || s.task.IdempotencyKey != idem {
		return nil, service.ErrRHVideoNotFound
	}
	return s.Get(ctx, s.task.ID, u, k, g)
}

func TestRHVideoHandlerRoutesAndReplay(t *testing.T) {
	h, slots, bindings, up := newGrokMediaSlotHandler(t, false, false, service.PlatformOpenAI, "https://www.runninghub.ai/openapi/v2")
	store := &rhHandlerStore{}
	service.NewRHVideoRuntime(h.gatewayService, store, nil)
	up.call = func(req *http.Request, id int64) (*http.Response, error) {
		require.Equal(t, store.task.AccountID, id)
		require.Equal(t, "https://www.runninghub.ai/openapi/v2/bytedance/seedance-2.6-global-token/text-to-video", req.URL.String())
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"QUEUED","taskId":"1234567890123456789"}`))}, nil
	}
	call := func(method, body string, keyID int64) *httptest.ResponseRecorder {
		c, w := grokMediaSlotContext(context.Background(), method == "POST")
		k, _ := middleware.GetAPIKeyFromContext(c)
		k.ID = keyID
		k.Group.Platform = service.PlatformOpenAI
		k.Group.RateMultiplier = 1.7
		k.Group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"rh-seedance-2.6"}}
		k.User.Concurrency = 2
		c.Request = httptest.NewRequest(method, "/api/v3/contents/generations/tasks", strings.NewReader(body))
		c.Request.Header.Set("Idempotency-Key", "retry-001")
		if method == "GET" {
			c.Params = gin.Params{{Key: "task_id", Value: store.task.ID}}
		}
		h.SeedanceTasks(c)
		return w
	}
	const input = `{"model":"rh-seedance-2.6","content":[{"type":"text","text":"a wave"}]}`
	require.Equal(t, 403, call("POST", strings.Replace(input, "2.6", "2.5", 1), 20).Code)
	w := call("POST", input, 20)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.NotNil(t, store.task)
	require.Contains(t, w.Body.String(), store.task.ID)
	require.NotContains(t, w.Body.String(), store.task.UpstreamID)
	require.Equal(t, 1.7, store.task.RateMultiplier)
	require.Equal(t, 7.0, store.task.BalancePerUSD)
	require.Equal(t, 23.8, store.task.HoldBalance)
	require.Contains(t, w.Body.String(), `"hold_balance":23.8`)
	require.Contains(t, w.Body.String(), `"hold_usd":23.8`)
	require.Equal(t, 200, call("POST", input, 20).Code)
	require.Equal(t, 409, call("POST", input+" ", 20).Code)
	require.Equal(t, 404, call("GET", "", 21).Code)
	store.task.Status = "review"
	store.task.VideoURL = "https://cdn.example.org/result.mp4"
	require.NotContains(t, call("GET", "", 20).Body.String(), store.task.VideoURL)
	store.task.Status = "succeeded"
	store.task.UpdatedAt = time.Now()
	store.task.ActualCost = 1.25
	w = call("GET", "", 20)
	require.Contains(t, w.Body.String(), store.task.VideoURL)
	require.Contains(t, w.Body.String(), `"cost_usd":1.25`)
	require.Contains(t, w.Body.String(), `"cost_balance":1.25`)
	require.Equal(t, 1, up.calls)
	require.Empty(t, bindings.pending)
	slots.assertReleased(t)
}
