//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type rhUploadStub struct {
	HTTPUpstream
	calls int
	do    func(*http.Request, string, int64, int) (*http.Response, error)
}

func (s *rhUploadStub) Do(r *http.Request, proxy string, account int64, concurrency int) (*http.Response, error) {
	s.calls++
	return s.do(r, proxy, account, concurrency)
}

const rhUploadTestURL = "https://media.runninghub.ai/input/openapi/asset.png?sig=mock%2Ftest&time=1%3B2"

func TestRHVideoUploadMedia(t *testing.T) {
	for _, media := range []struct{ ext, mime, kind string }{
		{"jpg", "image/jpeg", "image"}, {"png", "image/png", "image"}, {"webp", "image/webp", "image"},
		{"mp4", "video/mp4", "video"}, {"wav", "audio/wav", "audio"}, {"mp3", "audio/mpeg", "audio"},
	} {
		t.Run(media.ext, func(t *testing.T) {
			a := rhAdapterAccount()
			a.Concurrency = 3
			a.Proxy = &Proxy{ID: 2, Protocol: "http", Host: "proxy.example.org", Port: 8080}
			a.ProxyID = &a.Proxy.ID
			raw := []byte("data\x00\xff\r\n--payload")
			src := bytes.NewReader(raw)
			want := strings.Replace(rhUploadTestURL, ".png", "."+media.ext, 1)
			up := &rhUploadStub{do: func(r *http.Request, proxy string, account int64, concurrency int) (*http.Response, error) {
				require.Equal(t, len(raw), src.Len(), "no file bytes should be buffered before sending")
				require.Equal(t, a.ID, account)
				require.Equal(t, a.Proxy.URL(), proxy)
				require.Equal(t, a.Concurrency, concurrency)
				require.Equal(t, http.MethodPost, r.Method)
				require.Equal(t, rhVideoBase+"/media/upload/binary", r.URL.String())
				require.Equal(t, "Bearer "+a.GetCredential("api_key"), r.Header.Get("Authorization"))
				require.True(t, HTTPUpstreamPublicHostsOnly(r.Context()))
				require.True(t, HTTPUpstreamRedirectsDisabled(r.Context()))
				until, ok := r.Context().Deadline()
				require.True(t, ok && time.Until(until) > 0 && time.Until(until) <= 90*time.Second)
				require.Nil(t, r.GetBody)
				buf, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.Equal(t, r.ContentLength, int64(len(buf)))
				r.Body = io.NopCloser(bytes.NewReader(buf))
				mr, err := r.MultipartReader()
				require.NoError(t, err)
				p, err := mr.NextPart()
				require.NoError(t, err)
				require.Equal(t, "file", p.FormName())
				require.Equal(t, "reference."+media.ext, p.FileName())
				require.Equal(t, media.mime, p.Header.Get("Content-Type"))
				sent, err := io.ReadAll(p)
				require.NoError(t, err)
				require.Equal(t, raw, sent)
				_, err = mr.NextPart()
				require.ErrorIs(t, err, io.EOF)
				code, size := "0", fmt.Sprintf("%d", len(raw))
				if media.kind == "image" {
					code, size = "200", `"`+size+`"`
				}
				if media.ext == "jpg" || media.ext == "mp4" {
					code = `"` + code + `"`
				}
				return grokMediaContentStatusResponse(fmt.Sprintf(`{"code":%s,"data":{"type":%q,"size":%s,"download_url":%q}}`, code, media.kind, size, want)), nil
			}}
			svc := &OpenAIGatewayService{httpUpstream: up}
			got, err := svc.UploadRHVideoMedia(t.Context(), a, src, int64(len(raw)), media.mime)
			require.NoError(t, err)
			require.Equal(t, want, got)
			require.Equal(t, 1, up.calls)
		})
	}
}

func TestRHVideoUploadBeforeNetwork(t *testing.T) {
	up := &rhUploadStub{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		t.Fatal("invalid input must not reach provider")
		return nil, nil
	}}
	svc := &OpenAIGatewayService{httpUpstream: up}
	check := func(ctx context.Context, a *Account, file io.Reader, size int64, mime string) {
		t.Helper()
		got, err := svc.UploadRHVideoMedia(ctx, a, file, size, mime)
		require.Empty(t, got)
		require.Equal(t, ErrLauncherMediaUnavailable, err)
	}
	ctx := t.Context()
	file := strings.NewReader("data")
	check(ctx, nil, file, 4, "image/png")
	check(ctx, seedanceTestAccount(), file, 4, "image/png")
	check(ctx, rhAdapterAccount(), nil, 4, "image/png")
	check(ctx, rhAdapterAccount(), file, 0, "image/png")
	check(ctx, rhAdapterAccount(), file, 11<<20, "audio/wav")
	check(ctx, rhAdapterAccount(), file, (50<<20)+1, "video/mp4")
	check(ctx, rhAdapterAccount(), file, 4, "application/octet-stream")
	check(ctx, rhAdapterAccount(), file, 4, "image/png\r\nX-Header: extra")
	a := rhAdapterAccount()
	a.Credentials["api_key"] = "a\r\nb"
	check(ctx, a, file, 4, "image/png")
	a = rhAdapterAccount()
	a.ProxyID = &a.ID
	check(ctx, a, file, 4, "image/png")
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	check(stopped, rhAdapterAccount(), file, 4, "image/png")
	require.Zero(t, up.calls)
}

func TestRHVideoUploadRejectsUntrustedReceipt(t *testing.T) {
	ok := fmt.Sprintf(`{"code":0,"data":{"type":"image","size":"4","download_url":%q}}`, rhUploadTestURL)
	for _, tc := range []struct {
		status int
		body   string
		err    error
	}{
		{200, ok, errors.New("must not expose transport details")},
		{307, ok, nil}, {401, ok, nil}, {503, ok, nil},
		{200, ok + strings.Repeat(" ", 65536), nil},
		{200, ok + "{}", nil},
		{200, strings.Replace(ok, `"code":0,`, "", 1), nil},
		{200, strings.Replace(ok, `"code":0`, `"code":42`, 1), nil},
		{200, strings.Replace(ok, `"code":0`, `"code":"42"`, 1), nil},
		{200, strings.Replace(ok, `"code":0`, `"code":null`, 1), nil},
		{200, strings.Replace(ok, `"image"`, `"audio"`, 1), nil},
		{200, strings.Replace(ok, `"4"`, "5", 1), nil},
		{200, strings.Replace(ok, "download_url", "fileName", 1), nil},
		{200, strings.Replace(ok, "https://", "http://", 1), nil},
	} {
		up := &rhUploadStub{do: func(*http.Request, string, int64, int) (*http.Response, error) {
			resp := grokMediaContentStatusResponse(tc.body)
			resp.StatusCode = tc.status
			return resp, tc.err
		}}
		svc := &OpenAIGatewayService{httpUpstream: up}
		got, err := svc.UploadRHVideoMedia(t.Context(), rhAdapterAccount(), strings.NewReader("data"), 4, "image/png")
		require.Empty(t, got)
		require.Equal(t, ErrLauncherMediaUnavailable, err)
		require.Equal(t, 1, up.calls)
	}
}

func TestRHVideoUploadURL(t *testing.T) {
	for _, raw := range []string{
		"", "http://host.com/a", "https://localhost/file", "https://dev.lan/file",
		"https://cdn.internal/file", "https://host.local/file", "https://127.0.0.1/a",
		"https://8.8.8.8/a", "https://[::1]/file", "https://127.1/file", "https://0x7f000001/file",
		"https://cdn.com:443/file", "https://user@host.com/file", "https://sub.aigcwhale.top/file",
		"https://AIGCWhale.top/file", "https://cdn..com/file", "https://img.com/",
		"https://cdn.com/../file", "https://a.com/%2E%2E/asset", "https://cdn.com/f#fragment",
		"https://cdn.com/a\n", "https://cdn.com/a%0d", "https://cdn.com/a?x=%09",
		"https://cdn.com/file%5cname", "https://cdn.com/" + strings.Repeat("a", 4096),
	} {
		require.False(t, validRHUploadURL(raw))
	}
	require.True(t, validRHUploadURL(rhUploadTestURL))
}
