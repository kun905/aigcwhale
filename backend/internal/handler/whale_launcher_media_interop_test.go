//go:build unit && windows

package handler

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Optional, offline Windows contract test. The launcher suite talks only to
// loopback. Real upload, quote, permit, read and deletion handlers; only the
// paid provider is replaced with an echo of the original sample MP4.
func TestLauncherMediaWindows(t *testing.T) {
	suite := os.Getenv("AIWHALE_INTEROP_SUITE")
	dir := os.Getenv("AIWHALE_VIDEO_SAMPLE_DIR")
	if suite == "" || dir == "" {
		t.Skip("set AIWHALE_INTEROP_SUITE and AIWHALE_VIDEO_SAMPLE_DIR to run the Windows integration test")
	}
	require.True(t, filepath.IsAbs(suite) && filepath.Base(suite) == "Suite.exe" && filepath.IsAbs(dir))
	f := newLauncherMediaFixture(t, true)
	f.call("/video", `{"enabled":true}`, 200)
	h := ProvideAPIKeyHandler(f.svc, service.NewImageTaskService(nil))
	f.router.GET("/api/v1/launcher/status", h.LauncherStatus)
	f.router.POST("/api/v1/launcher/video-quote", h.LauncherVideoQuote)
	f.router.POST("/api/v1/launcher/video-token", h.LauncherVideoToken)
	const id = "rhv_052f532a-6288-42a4-8ebc-811f2fdc3bc4"
	var uploads, deletes, orders, reads, estimates atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch path {
		case service.LauncherVideoTasks, service.LauncherVideoTasks + "/" + id:
			key, err := f.svc.GatewayCredential(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), r.Method, path)
			if err != nil || key == nil {
				w.WriteHeader(403)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if path == service.LauncherVideoTasks {
				body, err := io.ReadAll(io.LimitReader(r.Body, 32769))
				if err != nil || !key.CheckVideoQuote(r.Header.Get("Idempotency-Key"), body) ||
					strings.Contains(string(body), dir) || strings.Contains(string(body), "local.invalid") ||
					strings.Count(string(body), "video-material?token=") != 3 ||
					gjson.GetBytes(body, "content.1.role").String() != "reference_image" ||
					gjson.GetBytes(body, "content.2.role").String() != "reference_video" ||
					gjson.GetBytes(body, "content.3.role").String() != "reference_audio" {
					w.WriteHeader(400)
					return
				}
				orders.Add(1)
				fmt.Fprintf(w, `{"id":"%s","status":"running","model":"rh-seedance-2.0-mini","duration":4,"resolution":"480p"}`, id)
			} else {
				reads.Add(1)
				fmt.Fprintf(w, `{"id":"%s","status":"succeeded","model":"rh-seedance-2.0-mini","duration":4,"resolution":"480p","usage":{"cost_balance":0},"content":{"video_url":"https://sub.aigcwhale.top/fixture-result"}}`, id)
			}
		case "/fixture-result":
			http.ServeFile(w, r, filepath.Join(dir, "flower.mp4"))
		default:
			if path == "/api/v1/launcher/video-upload" {
				uploads.Add(1)
			}
			if path == "/api/v1/launcher/video-quote" {
				estimates.Add(1)
			}
			if path == mediaPath && r.Method == http.MethodDelete {
				deletes.Add(1)
			}
			f.router.ServeHTTP(w, r)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, suite, "video-local-interop", server.URL)
	cmd.Dir = filepath.Dir(suite)
	output, err := cmd.CombinedOutput()
	t.Logf("%s", output)
	require.NoError(t, err)
	require.Contains(t, string(output), "video interop checks passed.")
	require.EqualValues(t, 6, uploads.Load())
	require.EqualValues(t, 3, deletes.Load())
	require.EqualValues(t, 4, estimates.Load())
	require.EqualValues(t, 1, orders.Load())
	require.EqualValues(t, 1, reads.Load())
}
