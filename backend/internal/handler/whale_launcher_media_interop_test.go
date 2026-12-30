//go:build unit && windows

package handler

import (
	"context"
	"crypto/sha256"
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
	for _, provider := range []string{"local", "runninghub"} {
		t.Run(provider, func(t *testing.T) {
			runLauncherMediaWindows(t, suite, dir, provider)
		})
	}
}

func runLauncherMediaWindows(t *testing.T, suite, dir, provider string) {
	f := newLauncherMediaProviderFixture(t, true, provider)
	type sample struct {
		name   string
		size   int64
		digest [32]byte
		calls  atomic.Int32
	}
	samples := map[string]*sample{
		"image/jpeg": {name: "dog.jpg"},
		"video/mp4":  {name: "flower.mp4"},
		"audio/wav":  {name: "bark2.wav"},
	}
	for _, ref := range samples {
		data, err := os.ReadFile(filepath.Join(dir, ref.name))
		require.NoError(t, err)
		ref.size = int64(len(data))
		ref.digest = sha256.Sum256(data)
	}
	f.svc.SetLauncherMediaUploader(fixtureUploader(func(ctx context.Context, group int64, file io.Reader, size int64, mime string) (string, error) {
		ref := samples[mime]
		if provider != "runninghub" || group != 33 || ctx.Err() != nil || ref == nil || size != ref.size {
			t.Error("unexpected upload mode, group or media metadata")
			return "", service.ErrLauncherMediaUnavailable
		}
		data, err := io.ReadAll(file)
		if err != nil || sha256.Sum256(data) != ref.digest {
			t.Errorf("changed %s bytes", mime)
			return "", service.ErrLauncherMediaInput
		}
		return fmt.Sprintf("https://media.example.com/input/openapi/%d/%s?signature=fixture-only", ref.calls.Add(1), ref.name), nil
	}))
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
					strings.Contains(string(body), "media.example.com") || strings.Contains(string(body), "fixture-only") ||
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
				mode := r.Header.Values(mediaModeHeader)
				if (provider == "runninghub" && (len(mode) != 1 || mode[0] != "runninghub-v1")) || (provider == "local" && len(mode) != 0) {
					t.Error("launcher did not use the advertised upload mode")
					w.WriteHeader(400)
					return
				}
			}
			if path == "/api/v1/launcher/video-quote" {
				estimates.Add(1)
			}
			if path == mediaPath && r.Method == http.MethodDelete {
				deletes.Add(1)
			}
			// Inspect launcher responses before delivering them to the client.
			// A provider URL must stay within the server even on failure.
			rec := httptest.NewRecorder()
			f.router.ServeHTTP(rec, r)
			if strings.Contains(rec.Body.String(), "media.example.com") || strings.Contains(fmt.Sprint(rec.Header()), "media.example.com") {
				t.Error("launcher response exposed a provider URL")
				w.WriteHeader(500)
				return
			}
			if provider == "runninghub" && path == "/api/v1/launcher/video-upload" && rec.Code == 200 {
				href := gjson.GetBytes(rec.Body.Bytes(), "data.url").String()
				if !strings.HasPrefix(href, "https://sub.aigcwhale.top"+mediaPath+"?token=") {
					t.Error("missing opaque launcher receipt")
					w.WriteHeader(500)
					return
				}
				for _, method := range []string{"GET", "HEAD"} {
					probe := httptest.NewRecorder()
					f.router.ServeHTTP(probe, httptest.NewRequest(method, href, nil))
					if probe.Code != 404 || probe.Header().Get("Location") != "" || probe.Body.Len() != 0 {
						t.Errorf("%s exposed a private reference", method)
					}
				}
			}
			for k, values := range rec.Header() {
				w.Header()[k] = values
			}
			w.WriteHeader(rec.Code)
			_, _ = w.Write(rec.Body.Bytes())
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
	require.NotContains(t, string(output), "media.example.com")
	require.NotContains(t, string(output), "fixture-only")
	for _, ref := range samples {
		if provider == "runninghub" {
			require.EqualValues(t, 2, ref.calls.Load(), ref.name)
		} else {
			require.Zero(t, ref.calls.Load(), ref.name)
		}
	}
	require.EqualValues(t, 6, uploads.Load())
	require.EqualValues(t, 3, deletes.Load())
	require.EqualValues(t, 4, estimates.Load())
	require.EqualValues(t, 1, orders.Load())
	require.EqualValues(t, 1, reads.Load())
}
