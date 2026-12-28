//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const rhMini = "seedance-2.0-global-mini"
const rhTestBody = `{"model":"client-alias","content":[{"type":"text","text":"a sailboat"}]}`

func rhAdapterAccount() *Account {
	a := seedanceTestAccount()
	a.Credentials["base_url"] = rhVideoBase + "/"
	return a
}

func TestRHVideoSubmitRoutes(t *testing.T) {
	for _, model := range []string{rhMini, "seedance-2.0-global", "seedance-2.0-global-fast",
		"seedance-2.5-global-token", "seedance-2.5-flash-global-token",
		"seedance-2.6-global-token", "seedance-2.6-flash-global-token"} {
		t.Run(model, func(t *testing.T) {
			for _, tt := range []struct{ path, content, payload string }{
				{"text-to-video", "", ""},
				{"image-to-video",
					`,{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.org/1.png"}},{"type":"image_url","role":"last_frame","image_url":{"url":"https://example.org/2.png"}}`,
					`,"firstFrameUrl":"https://example.org/1.png","lastFrameUrl":"https://example.org/2.png"`},
				{"multimodal-video",
					`,{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.org/a.png"}},{"type":"video_url","role":"reference_video","video_url":{"url":"https://example.org/b.mp4"}},{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://example.org/c.mp3"}}`,
					`,"imageUrls":["https://example.org/a.png"],"videoUrls":["https://example.org/b.mp4"],"audioUrls":["https://example.org/c.mp3"]`},
			} {
				body := `{"model":"client-alias","duration":15,"resolution":"720p","seed":0,"ratio":"16:9","generate_audio":false,"content":[{"type":"text","text":"boat"}` + tt.content + `]}`
				in, err := ParseRHVideo([]byte(body), model)
				require.NoError(t, err)
				require.Equal(t, model, in.Model)
				require.Equal(t, "720p", in.Resolution)
				require.Equal(t, 15, in.Seconds)
				up := &grokMediaContentUpstreamStub{response: grokMediaContentStatusResponse(`{"taskId":"1234567890123456789","status":"QUEUED"}`)}
				s := &OpenAIGatewayService{httpUpstream: up}
				a := rhAdapterAccount()
				res, err := s.SubmitRHVideo(context.Background(), a, in)
				require.NoError(t, err)
				require.Equal(t, &RHVideoResult{ID: "1234567890123456789", Status: "queued"}, res)
				require.Len(t, up.requests, 1)
				req := up.request
				require.Equal(t, http.MethodPost, req.Method)
				require.Equal(t, rhVideoBase+"/bytedance/"+model+"/"+tt.path, req.URL.String())
				require.Equal(t, "Bearer "+a.GetCredential("api_key"), req.Header.Get("Authorization"))
				require.True(t, HTTPUpstreamRedirectsDisabled(req.Context()))
				require.True(t, HTTPUpstreamPublicHostsOnly(req.Context()))
				sent, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				if tt.path == "multimodal-video" && !strings.HasPrefix(model, "seedance-2.0-") {
					tt.payload += `,"omniReferenceTaskType":"reference"`
				}
				require.JSONEq(t, `{"prompt":"boat","duration":"15","resolution":"720p","seed":0,"ratio":"16:9","generateAudio":false`+tt.payload+`}`, string(sent))
			}
		})
	}
}

func TestRHVideoInputRestrictions(t *testing.T) {
	in, err := ParseRHVideo([]byte(rhTestBody), rhMini)
	require.NoError(t, err)
	require.Equal(t, "480p", in.Resolution)
	require.Equal(t, 4, in.Seconds)
	in, err = ParseRHVideo([]byte(rhTestBody), "seedance-2.6-global-token")
	require.NoError(t, err)
	require.Equal(t, "720p", in.Resolution)
	_, err = ParseRHVideo([]byte(strings.TrimSuffix(rhTestBody, "}")+`,"resolution":"480p"}`), "seedance-2.6-global-token")
	require.Error(t, err)
	for _, model := range []string{"", "../other", "seedance-unknown", "https://example.org", "seedance-2.5-flash-token", "seedance-2.5-token"} {
		_, err := ParseRHVideo([]byte(rhTestBody), model)
		require.Error(t, err)
	}
	for _, extra := range []string{`"resolution":"1080p"`, `"duration":-1`, `"duration":16`, `"duration":3`,
		`"ratio":"wrong"`, `"seed":2147483648`, `"seed":-3`, `"usd":0`, `"callback":"https://example.org"`} {
		_, err := ParseRHVideo([]byte(strings.TrimSuffix(rhTestBody, "}")+","+extra+"}"), rhMini)
		require.Error(t, err, extra)
	}
	for _, item := range []string{
		`{"type":"unknown"}`,
		`{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}`,
		`{"type":"image_url","image_url":{"url":"https://private@example.org/"}}`,
		`{"type":"image_url","image_url":{"url":"http://127.0.0.1/"}}`,
		`{"type":"image_url","role":"last_frame","image_url":{"url":"https://example.org/last"}}`,
		`{"type":"video_url","role":"first_frame","video_url":{"url":"https://example.org/1"}}`,
		`{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.org/1"}},{"type":"image_url","image_url":{"url":"https://example.org/ref"}}`,
	} {
		_, err := ParseRHVideo([]byte(strings.TrimSuffix(rhTestBody, "]}")+","+item+"]}"), rhMini)
		require.Error(t, err, item)
	}
	for _, tc := range []struct {
		model string
		count int
	}{{rhMini, 9}, {"seedance-2.5-global-token", 30}, {"seedance-2.5-flash-global-token", 10},
		{"seedance-2.6-global-token", 30}, {"seedance-2.6-flash-global-token", 10}} {
		const image = `,{"type":"image_url","image_url":{"url":"https://example.org/1.jpg"}}`
		body := strings.TrimSuffix(rhTestBody, "]}") + strings.Repeat(image, tc.count)
		_, err := ParseRHVideo([]byte(body+"]}"), tc.model)
		require.NoError(t, err)
		_, err = ParseRHVideo([]byte(body+image+"]}"), tc.model)
		require.Error(t, err)
	}
}

func TestRHVideoQueryUsage(t *testing.T) {
	for _, v := range []string{`"0.20"`, `0.20`, `"NaN"`, `"Inf"`, `null`, `-0.1`, `0`} {
		raw := fmt.Sprintf(`{"status":"SUCCESS","taskId":"123","results":[{"outputType":"text","url":"https://example.org/file"},{"outputType":"MP4","url":"https://example.org/movie.mp4"}],"usage":{"consumeMoney":99,"thirdPartyConsumeMoney":%s,"billingSeconds":"4"}}`, v)
		up := &grokMediaContentUpstreamStub{response: grokMediaContentStatusResponse(raw)}
		s := &OpenAIGatewayService{httpUpstream: up}
		res, err := s.QueryRHVideo(context.Background(), rhAdapterAccount(), "123")
		require.NoError(t, err)
		require.Equal(t, "succeeded", res.Status)
		require.Equal(t, "https://example.org/movie.mp4", res.URL)
		require.Equal(t, 4, res.BillingSeconds)
		require.Equal(t, rhVideoBase+"/query", up.request.URL.String())
		sent, err := io.ReadAll(up.request.Body)
		require.NoError(t, err)
		require.JSONEq(t, `{"taskId":"123"}`, string(sent))
		if v == "0.20" || v == `"0.20"` {
			require.NotNil(t, res.USD)
			require.Equal(t, 0.2, *res.USD)
		} else {
			require.Nil(t, res.USD)
		}
	}
}

func TestRHVideoOutcomeHandling(t *testing.T) {
	for _, tc := range []struct {
		code                  int
		expected, raw, status string
	}{
		{400, "", `{"errorMessage":"sensitive"}`, "failed"},
		{200, "", `{"status":"FAILED","errorCode":"sensitive"}`, "failed"},
		{200, "", `{"status":"SUCCESS","taskId":"1"}`, "running"},
		{200, "1", `{"status":"RUNNING","taskId":"1","usage":{"thirdPartyConsumeMoney":"1.2"}}`, "running"},
		{200, "1", `{"status":"FAILED","taskId":"1","errorMessage":"sensitive"}`, "failed"},
		{200, "1", `{"status":"CANCELLED","taskId":"1"}`, "cancelled"},
		{200, "1", `{"status":"FAILED","taskId":"2"}`, ""},
		{200, "1", `{"status":"SUCCESS","taskId":"1","results":[{"outputType":"mp4","url":"http://example.org/1"}]}`, ""},
		{200, "", `{"status":"QUEUED"}`, ""},
		{200, "", `{}`, ""},
		{200, "", `malformed`, ""},
		{401, "1", `{"status":"FAILED","taskId":"1"}`, ""},
		{408, "", `{}`, ""},
		{500, "", `{"status":"FAILED"}`, ""},
	} {
		res, err := parseRHVideoResponse([]byte(tc.raw), tc.code, tc.expected)
		if tc.status == "" {
			require.Error(t, err)
			require.Nil(t, res)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, tc.status, res.Status)
		require.Nil(t, res.USD)
		require.NotContains(t, res.ErrorCode, "sensitive")
	}
}

func TestRHVideoNoRetryOrCrossProviderCredential(t *testing.T) {
	in, err := ParseRHVideo([]byte(rhTestBody), rhMini)
	require.NoError(t, err)
	up := &grokMediaContentUpstreamStub{}
	s := &OpenAIGatewayService{httpUpstream: up}
	_, err = s.SubmitRHVideo(context.Background(), seedanceTestAccount(), in)
	require.Error(t, err)
	_, err = s.QueryRHVideo(context.Background(), rhAdapterAccount(), "../123")
	require.Error(t, err)
	require.Empty(t, up.requests)
	_, err = s.SubmitRHVideo(context.Background(), rhAdapterAccount(), in)
	require.Error(t, err)
	require.Len(t, up.requests, 1)
}
