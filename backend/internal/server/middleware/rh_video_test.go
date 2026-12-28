//go:build unit

package middleware

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRHVideoKeyScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const base = "/api/v3/contents/generations/tasks"
	for _, tt := range []struct {
		method, path string
		balance      float64
		want         int
	}{
		{"GET", base + "/rhv_abcd", 0, 204}, {"GET", "/v1/models", 0, 204},
		{"POST", base, 2, 204}, {"POST", base, 0, 403}, {"GET", base + "/ark-1", 2, 403},
		{"DELETE", base + "/rhv_abcd", 2, 403}, {"POST", "/v1/chat/completions", 2, 403},
		{"POST", "/v1/images/generations", 2, 403}, {"GET", "/v1/responses", 2, 403},
		{"POST", "/v1/videos/generations", 2, 403}, {"POST", "/v1/contents/generations/tasks", 2, 204},
	} {
		t.Run(tt.method+tt.path, func(t *testing.T) {
			g := &service.Group{ID: 42, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true,
				ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"rh-seedance-2.0-mini"}}}
			user := &service.User{ID: 7, Role: service.RoleUser, Status: service.StatusActive, Balance: tt.balance, Concurrency: 3}
			repo := &stubApiKeyRepo{
				getByKey: func(context.Context, string) (*service.APIKey, error) {
					return &service.APIKey{ID: 100, UserID: user.ID, Key: "video-test", Status: service.StatusActive, User: user, GroupID: &g.ID, Group: g}, nil
				},
				updateLastUsed: func(context.Context, int64, time.Time) error { return nil },
			}
			cfg := &config.Config{RunMode: config.RunModeStandard}
			svc := service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg)
			router := gin.New()
			router.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(svc, nil, cfg)))
			router.Handle(tt.method, tt.path, func(c *gin.Context) { c.Status(204) })
			req := httptest.NewRequest(tt.method, tt.path, nil)
			req.Header.Set("Authorization", "Bearer video-test")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.Equal(t, tt.want, w.Code, w.Body.String())
		})
	}
}
