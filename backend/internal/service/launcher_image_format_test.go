//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLauncherImageFormatGeneration(t *testing.T) {
	const relay = "https://relay.example.invalid/v1"
	for _, tc := range []struct {
		name        string
		baseURL     string
		device      bool
		oauth       bool
		model       string
		mappedModel string
		inputFormat string
		wantFormat  string
	}{
		{name: "paired device through relay", baseURL: relay, device: true, wantFormat: "b64_json"},
		{name: "official default", device: true},
		{name: "official explicit", baseURL: "https://api.openai.com/v1", device: true},
		{name: "official normalized host", baseURL: "https://API.OPENAI.COM.:443/v1", device: true},
		{name: "oauth", device: true, oauth: true},
		{name: "ordinary API", baseURL: relay},
		{name: "ordinary API keeps requested format", baseURL: relay, inputFormat: "url", wantFormat: "url"},
		{name: "other model", baseURL: relay, device: true, model: "gpt-image-2.5-sunburst"},
		{name: "other upstream model", baseURL: relay, device: true, mappedModel: "gpt-image-2.5-flare"},
		{name: "other model mapped to image 2", baseURL: relay, device: true, model: "gpt-image-2.5-flare", mappedModel: "gpt-image-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := tc.model
			if model == "" {
				model = "gpt-image-2"
			}
			fields := map[string]any{"model": model, "prompt": "a blue cloud", "size": "1024x1024", "n": 1}
			if tc.inputFormat != "" {
				fields["response_format"] = tc.inputFormat
			}
			body, err := json.Marshal(fields)
			require.NoError(t, err)
			original := bytes.Clone(body)
			c, _ := newOpenAIImagesTestContext(t, body)
			c.Set("api_key", &APIKey{LauncherImage: tc.device})
			account := newOpenAIImagesAPIKeyAccount()
			account.Credentials["base_url"] = tc.baseURL
			if tc.oauth {
				account = directImagesTestAccount()
			}
			upstream := &httpUpstreamRecorder{resp: openAIImagesJSONResponse()}
			svc := newOpenAIImagesTestService(upstream)
			parsed, err := svc.ParseOpenAIImagesRequest(c, body)
			require.NoError(t, err)
			_, err = svc.ForwardImages(context.Background(), c, account, body, parsed, tc.mappedModel)
			require.NoError(t, err)
			require.Len(t, upstream.requests, 1)
			require.Equal(t, http.MethodPost, upstream.lastReq.Method)
			require.Equal(t, original, body)
			require.Equal(t, tc.inputFormat, parsed.ResponseFormat)
			var sent map[string]any
			require.NoError(t, json.Unmarshal(upstream.lastBody, &sent))
			if tc.wantFormat == "" {
				require.NotContains(t, sent, "response_format")
			} else {
				require.Equal(t, tc.wantFormat, sent["response_format"])
			}
			require.Equal(t, fields["prompt"], sent["prompt"])
			if !tc.oauth {
				if tc.wantFormat != "" {
					fields["response_format"] = tc.wantFormat
				}
				if tc.mappedModel != "" {
					fields["model"] = tc.mappedModel
				}
				want, err := json.Marshal(fields)
				require.NoError(t, err)
				require.JSONEq(t, string(want), string(upstream.lastBody))
			}
		})
	}
}

func TestLauncherImageFormatEdits(t *testing.T) {
	for _, tc := range []struct {
		name       string
		device     bool
		relay      bool
		wantFormat bool
	}{
		{"device relay", true, true, true},
		{"device official", true, false, false},
		{"ordinary relay", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			w := multipart.NewWriter(&body)
			require.NoError(t, w.WriteField("model", "gpt-image-2"))
			require.NoError(t, w.WriteField("prompt", " edit the cloud "))
			require.NoError(t, w.WriteField("n", "1"))
			reference := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0xff}
			file, err := w.CreateFormFile("image", "cloud.png")
			require.NoError(t, err)
			_, err = file.Write(reference)
			require.NoError(t, err)
			require.NoError(t, w.Close())
			c, _ := newOpenAIImagesTestContext(t, body.Bytes())
			c.Request.URL.Path = openAIImagesEditsEndpoint
			c.Request.Header.Set("Content-Type", w.FormDataContentType())
			c.Set("api_key", &APIKey{LauncherImage: tc.device})
			account := newOpenAIImagesAPIKeyAccount()
			if tc.relay {
				account.Credentials["base_url"] = "https://relay.example.invalid/v1"
			}
			upstream := &httpUpstreamRecorder{resp: openAIImagesJSONResponse()}
			svc := newOpenAIImagesTestService(upstream)
			parsed, err := svc.ParseOpenAIImagesRequest(c, body.Bytes())
			require.NoError(t, err)
			_, err = svc.ForwardImages(context.Background(), c, account, body.Bytes(), parsed, "")
			require.NoError(t, err)
			require.Len(t, upstream.requests, 1)
			require.Equal(t, http.MethodPost, upstream.lastReq.Method)
			require.Equal(t, openAIImagesEditsEndpoint, upstream.lastReq.URL.Path)
			require.Empty(t, parsed.ResponseFormat)
			require.NotContains(t, body.String(), "response_format")
			mediaType, params, err := mime.ParseMediaType(upstream.lastReq.Header.Get("Content-Type"))
			require.NoError(t, err)
			require.Equal(t, "multipart/form-data", mediaType)
			reader := multipart.NewReader(bytes.NewReader(upstream.lastBody), params["boundary"])
			values := map[string][]string{}
			for {
				part, err := reader.NextPart()
				if err == io.EOF {
					break
				}
				require.NoError(t, err)
				if part.FormName() == "image" {
					require.Equal(t, "cloud.png", part.FileName())
					require.Equal(t, "application/octet-stream", part.Header.Get("Content-Type"))
				}
				data, err := io.ReadAll(part)
				require.NoError(t, err)
				values[part.FormName()] = append(values[part.FormName()], string(data))
			}
			want := map[string][]string{"model": {"gpt-image-2"}, "prompt": {" edit the cloud "}, "n": {"1"}, "image": {string(reference)}}
			if tc.wantFormat {
				want["response_format"] = []string{"b64_json"}
			}
			require.Equal(t, want, values)
		})
	}
}

func TestLauncherImageFormatNoRetryOrURLDownload(t *testing.T) {
	body := []byte(`{"model":"gpt-image-2","prompt":"cloud"}`)
	c, _ := newOpenAIImagesTestContext(t, body)
	c.Set("api_key", &APIKey{LauncherImage: true})
	resp := openAIImagesJSONResponse()
	resp.Body = io.NopCloser(strings.NewReader(`{"data":[{"url":"https://cdn.example.invalid/fixture.png"}]}`))
	upstream := &httpUpstreamRecorder{resp: resp}
	svc := newOpenAIImagesTestService(upstream)
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	_, err = svc.ForwardImages(context.Background(), c, b64BackfillAccount(true), body, parsed, "")
	require.NoError(t, err)
	require.Len(t, upstream.requests, 1)
	require.Equal(t, http.MethodPost, upstream.lastReq.Method)
	require.JSONEq(t, `{"model":"gpt-image-2","prompt":"cloud","response_format":"b64_json"}`, string(upstream.lastBody))
}
