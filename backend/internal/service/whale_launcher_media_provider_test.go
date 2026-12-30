//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type launcherUploadRepo struct {
	AccountRepository
	current *Account
}

func (r launcherUploadRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, group int64, platform string) ([]Account, error) {
	if group != 33 || platform != PlatformOpenAI {
		return nil, ErrRHVideoUnavailable
	}
	return []Account{*seedanceTestAccount(), *rhAdapterAccount()}, nil
}

func (r launcherUploadRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	if id != r.current.ID {
		return nil, ErrRHVideoUnavailable
	}
	return r.current, nil
}

func TestLauncherMediaOfficialLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	m, err := openLauncherMediaStore(dir)
	require.NoError(t, err)
	s := &APIKeyService{launcherMedia: m}
	t.Cleanup(s.StopLauncherMedia)
	a := rhAdapterAccount()
	a.GroupIDs = []int64{33}
	a.Status, a.Schedulable = StatusActive, true
	var data bytes.Buffer
	require.NoError(t, png.Encode(&data, image.NewGray(image.Rect(0, 0, 1, 1))))
	entry := launcherMediaEntry{user: 1, device: 39, size: int64(data.Len()), ext: "png"}
	up := &rhUploadStub{do: func(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
		require.Equal(t, a.ID, id)
		require.Equal(t, rhVideoBase+"/media/upload/binary", req.URL.String())
		reader, err := req.MultipartReader()
		require.NoError(t, err)
		part, err := reader.NextPart()
		require.NoError(t, err)
		got, err := io.ReadAll(part)
		require.NoError(t, err)
		require.Equal(t, data.Bytes(), got)
		return grokMediaContentStatusResponse(fmt.Sprintf(`{"code":0,"data":{"type":"image","size":"%d","download_url":"%s"}}`, data.Len(), rhUploadTestURL)), nil
	}}
	runtime := NewRHVideoRuntime(&OpenAIGatewayService{accountRepo: launcherUploadRepo{current: a}, httpUpstream: up}, nil, s)
	require.Same(t, runtime, s.launcherUploader)
	forward := func(file io.Reader) (string, error) {
		return s.launcherUploader.UploadLauncherMedia(context.Background(), 33, file, entry.size, "image/png")
	}
	upload := func() (*LauncherMediaReceipt, error) {
		return m.putWithProvider(entry, bytes.NewReader(data.Bytes()), func() error { return nil }, forward)
	}
	// A changed group or paused account must not receive any file.
	a.GroupIDs = []int64{32}
	_, err = upload()
	require.ErrorIs(t, err, ErrLauncherMediaUnavailable)
	a.GroupIDs = []int64{33}
	a.Schedulable = false
	_, err = upload()
	require.ErrorIs(t, err, ErrLauncherMediaUnavailable)
	require.Zero(t, up.calls)
	a.Schedulable = true
	rc, err := upload()
	require.NoError(t, err)
	require.Equal(t, 1, up.calls)
	require.Equal(t, rhHash(data.Bytes()), rc.SHA256)
	require.NotContains(t, rc.URL, "runninghub")
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, files)
	in := &RHVideoInput{payload: rhVideoPayload{FirstFrame: rc.URL}}
	require.True(t, m.allowed(in, 1, 39))
	require.Equal(t, rc.URL, in.payload.FirstFrame)
	require.False(t, m.allowed(in, 1, 40))
	token := strings.TrimPrefix(rc.URL, launcherMediaURL)
	f, _ := s.OpenLauncherVideoMedia(token)
	require.Nil(t, f)
	key := launcherDigest(token)
	e := m.entries[key]
	require.Empty(t, e.name)
	require.Equal(t, rhUploadTestURL, e.remoteURL)
	e.expires = time.Now().Unix() - 1
	m.entries[key] = e
	require.False(t, m.allowed(in, 1, 39))
	m.cleanup()
	require.Empty(t, m.entries)
	rc, err = upload()
	require.NoError(t, err)
	in.payload.FirstFrame = rc.URL
	s.StopLauncherMedia()
	s.launcherMedia, err = openLauncherMediaStore(dir)
	require.NoError(t, err)
	require.False(t, s.launcherMedia.allowed(in, 1, 39))
	require.Empty(t, s.launcherMedia.entries)
}

type launcherUploadLedger struct {
	RHVideoStore
	saved *RHVideoTask
}

func (l *launcherUploadLedger) Reserve(_ context.Context, task *RHVideoTask, _, _ int) (*RHVideoTask, bool, error) {
	if l.saved != nil {
		return l.saved, false, nil
	}
	l.saved = task
	return task, true, nil
}
func (l *launcherUploadLedger) Submitted(context.Context, string, string, time.Time) error {
	return nil
}

// Exercise the production Create path through the outbound JSON serializer.
// The original signed body and the upstream body must remain distinct.
func TestRHVideoLauncherUploadCommit(t *testing.T) {
	const model = "rh-seedance-2.0-mini"
	const external = "https://example.org/unchanged.jpg?x=y"
	for _, tc := range []struct {
		name  string
		roles []string
	}{
		{"single", []string{"first_frame"}},
		{"pair", []string{"first_frame", "last_frame"}},
		{"omni", []string{"reference_image", "reference_image", "reference_video", "reference_audio"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := openLauncherMediaStore(filepath.Join(t.TempDir(), "private"))
			require.NoError(t, err)
			t.Cleanup((&APIKeyService{launcherMedia: m}).StopLauncherMedia)
			content := []any{map[string]string{"type": "text", "text": "flower"}}
			var urls []string
			for i, role := range tc.roles {
				kind := strings.TrimPrefix(role, "reference_")
				if strings.HasSuffix(role, "frame") {
					kind = "image"
				}
				ext := map[string]string{"image": "jpg", "audio": "wav", "video": "mp4"}[kind]
				value := fmt.Sprintf("https://media.runninghub.ai/input/openapi/%d.%s?sig=a%%2Fb&time=1", i, ext)
				token := fmt.Sprintf("%064x", i+1)
				m.entries[launcherDigest(token)] = launcherMediaEntry{user: 1, device: 39, ext: ext, remoteURL: value, expires: time.Now().Add(time.Minute).Unix()}
				link := launcherMediaURL + token
				if role == "reference_image" && i == 1 {
					link, value = external, external
				}
				urls = append(urls, value)
				field := kind + "_url"
				content = append(content, map[string]any{"type": field, "role": role, field: map[string]string{"url": link}})
			}
			body, err := json.Marshal(map[string]any{"model": model, "duration": 4, "resolution": "480p", "ratio": "16:9", "generate_audio": true, "content": content})
			require.NoError(t, err)
			in, _, err := parseLauncherVideo(body)
			require.NoError(t, err)
			idem := strings.Repeat("a", 32)
			g := &Group{ID: 33, Platform: PlatformOpenAI, RateMultiplier: 1.5, AllowImageGeneration: true, ModelAllowlist: GroupModelAllowlist{Enabled: true, Models: []string{model}}}
			p := &launcherVideoPermit{media: m, device: 39, epoch: 8}
			k := &APIKey{ID: 11, Key: launcherVideoBillingPrefix + "fixture", Group: g, GroupID: &g.ID, UserID: 1, User: &User{ID: 1, Concurrency: 1}, launcherVideo: p}
			original := rhHash(body)
			p.signature = videoSubject(p.device, p.epoch, k, rhVideoHold(in, g.RateMultiplier), idem, videoQuoteBinding(in, model, original))
			up := &grokMediaContentUpstreamStub{response: grokMediaContentStatusResponse("{\"taskId\":\"12345\",\"status\":\"RUNNING\"}")}
			ledger := &launcherUploadLedger{}
			rt := NewRHVideoRuntime(&OpenAIGatewayService{accountRepo: rhWorkerRepo{}, httpUpstream: up}, ledger, nil)
			ctx := context.Background()
			_, err = rt.Create(ctx, k, rhAdapterAccount(), model, idem, bytes.Replace(body, []byte("flower"), []byte("other"), 1))
			require.ErrorIs(t, err, ErrRHVideoUnsupported)
			require.Nil(t, ledger.saved)
			saved, err := rt.Create(ctx, k, rhAdapterAccount(), model, idem, body)
			require.NoError(t, err)
			require.Equal(t, "running", saved.Status)
			require.Equal(t, original, saved.RequestHash)
			require.Equal(t, original, rhHash(body))
			require.Equal(t, rhHash([]byte(idem)), saved.IdempotencyKey)
			raw, err := io.ReadAll(up.request.Body)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "video-material")
			var sent rhVideoPayload
			require.NoError(t, json.Unmarshal(raw, &sent))
			switch tc.name {
			case "single":
				require.Equal(t, urls[0], sent.FirstFrame)
				require.Empty(t, sent.LastFrame)
			case "pair":
				require.Equal(t, urls, []string{sent.FirstFrame, sent.LastFrame})
			case "omni":
				require.Equal(t, urls[:2], sent.ImageURLs)
				require.Equal(t, urls[2:3], sent.VideoURLs)
				require.Equal(t, urls[3:], sent.AudioURLs)
				require.Equal(t, 9.975, saved.HoldBalance)
			}
			again, err := rt.Create(ctx, k, rhAdapterAccount(), model, idem, body)
			require.NoError(t, err)
			require.Equal(t, saved.ID, again.ID)
			require.Len(t, up.requests, 1)
		})
	}
}
