//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type launcherRoundTrip func(*http.Request) (*http.Response, error)

func (rt launcherRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return rt(req) }

func TestLauncherResultAddressPolicy(t *testing.T) {
	good := netip.MustParseAddr("8.8.8.8")
	for _, blocked := range []string{"0.0.0.0", "127.0.0.1", "192.168.1.1", "10.0.0.1", "169.254.1.1", "198.18.0.1", "100.64.1.1", "192.0.2.1", "::1", "::", "fc00::8", "fe80::5", "::ffff:127.0.0.1", "2001:db8::5", "2002::1", "64:ff9b::1", "ff02::1"} {
		_, err := launcherAddresses([]netip.Addr{good, netip.MustParseAddr(blocked)})
		require.Error(t, err, blocked)
	}
	_, err := launcherAddresses(nil)
	require.Error(t, err)
	got, err := launcherAddresses([]netip.Addr{netip.MustParseAddr("2606:4700:4700::1111"), good})
	require.NoError(t, err)
	require.Equal(t, []string{"8.8.8.8:443", "[2606:4700:4700::1111]:443"}, got)
}

const launcherTestLink = "https://cdn.example.invalid/s%2Fimage.png?sig=demo%2Bvalue&key=opaque/"

func TestLauncherResultPolicyAndLimits(t *testing.T) {
	cfg := new(config.Config)
	cfg.Security.URLAllowlist.Enabled = true
	cfg.Security.URLAllowlist.UpstreamHosts = []string{"cdn.example.invalid"}
	r := newLauncherResultReader(cfg)
	r.transport = launcherRoundTrip(func(_ *http.Request) (*http.Response, error) { t.Fatal("unexpected request"); return nil, nil })
	for _, link := range []string{"http://cdn.example.invalid/p.png", "https://cdn.example.invalid:8443/p.png", "https://guest@cdn.example.invalid/img", "https://cdn.example.invalid/image#fragment", "https://other.example.invalid/x", "https://127.0.0.1/x", "https://play.internal/foo", "https://[::1]/", "https://localhost/x", "file:///image", "https://cdn.example.invalid/" + strings.Repeat("x", 8192)} {
		payload := fmt.Appendf(nil, `{"data":[{"url":%q}]}`, link)
		encoded, reason := r.read(context.Background(), payload)
		require.Empty(t, encoded)
		require.NotEmpty(t, reason)
	}
	payload := fmt.Appendf(nil, `{"data":[{"url":%q}]}`, launcherTestLink)
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, reason := r.read(cancelCtx, payload)
	require.Equal(t, "link_timeout", reason)
	png, err := base64.StdEncoding.DecodeString(launcherTestPNG)
	require.NoError(t, err)
	for _, tc := range []struct {
		name   string
		status int
		size   int64
		body   []byte
		header http.Header
		reason string
	}{
		{"single", 200, int64(len(png)), png, nil, ""},
		{"chunked", 200, -1, png, nil, ""},
		{"partial", 206, -1, png, nil, "link_status"},
		{"no redirect", 302, 0, nil, http.Header{"Location": {"https://cdn.example.invalid/second"}}, "link_status"},
		{"expired", 403, 0, nil, nil, "link_status"},
		{"declared size", 200, launcherMaxReferenceBytes + 1, nil, nil, "image_too_large"},
		{"chunked limit", 200, -1, make([]byte, launcherMaxReferenceBytes+1), nil, "image_too_large"},
		{"compressed", 200, -1, png, http.Header{"Content-Encoding": {"gzip"}}, "link_status"},
		{"range", 200, -1, png, http.Header{"Content-Range": {"bytes 0-7/76"}}, "link_status"},
		{"wrong length", 200, 90, png, nil, "link_incomplete"},
		{"damaged", 200, -1, png[:len(png)-6], nil, "corrupt_image"},
		{"not image", 200, -1, []byte("<html>error</html>"), nil, "not_image"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			r.transport = launcherRoundTrip(func(req *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, launcherTestLink, req.URL.String())
				require.Equal(t, "GET", req.Method)
				require.Nil(t, req.Body)
				require.Len(t, req.Header, 2)
				require.Equal(t, "identity", req.Header.Get("Accept-Encoding"))
				require.NotEmpty(t, req.Header.Get("Accept"))
				_, ok := req.Context().Deadline()
				require.True(t, ok)
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(bytes.NewReader(tc.body)), Header: tc.header, ContentLength: tc.size}, nil
			})
			result, code := r.read(context.Background(), payload)
			require.Equal(t, tc.reason, code)
			require.Equal(t, 1, calls)
			if code == "" {
				require.Equal(t, launcherTestPNG, result)
			} else {
				require.Empty(t, result)
			}
		})
	}
}

func TestLauncherSingleLinkDeliveryBeforeSettlement(t *testing.T) {
	png, err := base64.StdEncoding.DecodeString(launcherTestPNG)
	require.NoError(t, err)
	for _, path := range []string{launcherGenerate, launcherEdit} {
		for _, tc := range []struct {
			name    string
			payload string
			ok      bool
			gets    int
			status  int
		}{
			{"url", `{"data":[{"url":"` + launcherTestLink + `"}]}`, true, 1, 200},
			{"network error", `{"data":[{"url":"` + launcherTestLink + `"}]}`, false, 1, 502},
			{"prefer inline", `{"data":[{"url":"` + launcherTestLink + `","b64_json":"` + launcherTestPNG + `"}]}`, true, 0, 200},
			{"multiple", `{"data":[{"url":"` + launcherTestLink + `"},{"url":"` + launcherTestLink + `"}]}`, true, 0, 502},
			{"damaged inline", `{"data":[{"url":"` + launcherTestLink + `","b64_json":"not-base64"}]}`, true, 0, 502},
			{"repeated url", `{"data":[{"url":"` + launcherTestLink + `","url":"` + launcherTestLink + `"}]}`, true, 0, 502},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				gw := &OpenAIGatewayHandler{cfg: new(config.Config)}
				h := NewAsyncImageHandler(service.NewImageTaskService(nil).WithLauncherRequests(&launcherTestLedger{}), gw)
				var posts, gets, charges int
				h.execute = func(_ string, c *gin.Context) {
					posts++
					c.Data(200, "application/json", []byte(tc.payload))
					key, _ := middleware.GetAPIKeyFromContext(c)
					gw.submitImageUsage(c, key, func(context.Context) { charges++ })
				}
				h.launcherResult.transport = launcherRoundTrip(func(req *http.Request) (*http.Response, error) {
					gets++
					require.Zero(t, charges)
					require.Equal(t, launcherTestLink, req.URL.String())
					require.Empty(t, req.Header.Get("Authorization"))
					require.Empty(t, req.Header.Get("Cookie"))
					if !tc.ok {
						return nil, fmt.Errorf("link must stay private %s", launcherTestLink)
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(png)), ContentLength: -1}, nil
				})
				router := launcherImageRouter(h, 9, true)
				id := uuid.NewString()
				mime, data := "application/json", []byte(launcherExample)
				if path == launcherEdit {
					var buf bytes.Buffer
					w := multipart.NewWriter(&buf)
					require.NoError(t, w.WriteField("model", "gpt-image-2"))
					require.NoError(t, w.WriteField("prompt", "change background"))
					part, err := w.CreateFormFile("image", "sample.png")
					require.NoError(t, err)
					_, err = part.Write(png)
					require.NoError(t, err)
					require.NoError(t, w.Close())
					mime, data = w.FormDataContentType(), buf.Bytes()
				}
				send := func() (int, string) {
					res := launcherPost(router, path, id, mime, data)
					return res.Code, res.Body.String()
				}
				status, body := send()
				require.Equal(t, tc.status, status)
				require.NotContains(t, body, "example.invalid")
				require.NotContains(t, body, "opaque")
				status, _ = send()
				require.Equal(t, 409, status)
				require.Equal(t, 1, posts)
				require.Equal(t, tc.gets, gets)
				if tc.status == 200 {
					require.Equal(t, 1, charges)
					require.JSONEq(t, `{"data":[{"b64_json":"`+launcherTestPNG+`"}]}`, body)
				} else {
					require.Zero(t, charges)
					require.Contains(t, body, "image_delivery_rejected")
				}
			})
		}
	}
}
