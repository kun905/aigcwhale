//go:build unit

package service

import (
	"context"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

type rhWorkerRepo struct{ AccountRepository }

func TestRHVideoWalletHolds(t *testing.T) {
	for _, tc := range []struct {
		model, resolution string
		rate, want        float64
	}{
		{"seedance-2.0-global-mini", "480p", 1.5, 2.10},
		{"seedance-2.0-global-mini", "720p", 1.5, 4.20},
		{"seedance-2.0-global-mini", "480p", 1, 1.40},
		{"seedance-2.5-global-token", "480p", 1.5, 21},
		{"seedance-2.6-global-token", "720p", 1.5, 21},
	} {
		in := &RHVideoInput{Model: tc.model, Resolution: tc.resolution, Seconds: 4}
		require.Equal(t, tc.want, rhVideoHold(in, tc.rate), tc.model)
	}
}

func (rhWorkerRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	a := rhAdapterAccount()
	if id != a.ID {
		return nil, ErrRHVideoUnavailable
	}
	return a, nil
}

type rhWorkerStore struct {
	RHVideoStore
	transition, code, url string
	usd                   float64
}

func (s *rhWorkerStore) Succeed(_ context.Context, id, url string, cost float64) error {
	s.transition, s.url, s.usd = "success", url, cost
	return nil
}
func (s *rhWorkerStore) Fail(_ context.Context, id, code string) error {
	s.transition, s.code = "failed", code
	return nil
}
func (s *rhWorkerStore) Review(_ context.Context, id, code string) error {
	s.transition, s.code = "review", code
	return nil
}
func (s *rhWorkerStore) Reschedule(_ context.Context, id, code string, _ time.Time) error {
	s.transition, s.code = "wait", code
	return nil
}

type rhGroupRepo struct{ GroupRepository }

func (rhGroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	return &Group{ID: id, Platform: PlatformOpenAI, Status: StatusActive, AllowImageGeneration: true, ModelAllowlist: GroupModelAllowlist{Enabled: true, Models: []string{"rh-seedance-2.5"}}}, nil
}
func TestRHVideoCreateGroupKey(t *testing.T) {
	repo := &customKeyRepoStub{apiKeyRepoStub: &apiKeyRepoStub{}}
	svc := newCustomKeyService(repo, nil, &config.Config{})
	svc.groupRepo = rhGroupRepo{}
	id := int64(52)
	for _, req := range []CreateAPIKeyRequest{{Name: "video", GroupID: &id, Quota: 1}, {Name: "video", GroupID: &id, RateLimit1d: 50}} {
		_, err := svc.Create(context.Background(), 7, req)
		require.ErrorIs(t, err, errRHVideoKeyLimits)
	}
	k, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{Name: "video", GroupID: &id})
	require.NoError(t, err)
	require.NotEmpty(t, k.Key)
	require.Equal(t, id, *k.GroupID)
	require.Len(t, repo.created, 1)
}
func TestRHVideoWorkerWithoutClient(t *testing.T) {
	for _, tc := range []struct {
		name, body, transition, code string
		age                          time.Duration
	}{
		{"running", `{"status":"RUNNING","taskId":"125"}`, "wait", "", time.Minute},
		{"mismatched", `{"status":"FAILED","taskId":"126"}`, "wait", "query_unavailable", time.Minute},
		{"failed", `{"status":"FAILED","taskId":"125"}`, "failed", "runninghub_task_failed", time.Minute},
		{"points are not cash", `{"status":"SUCCESS","taskId":"125","results":[{"outputType":"MP4","url":"https://example.com/file.mp4"}],"usage":{"settleMode":"POINT","thirdPartyConsumeMoney":"0.22"}}`, "wait", "missing_cost", time.Minute},
		{"missing price", `{"status":"SUCCESS","taskId":"125","results":[{"outputType":"MP4","url":"https://example.com/file.mp4"}]}`, "wait", "missing_cost", time.Minute},
		{"expired", `{"status":"RUNNING","taskId":"125"}`, "review", "poll_timeout", 25 * time.Hour},
		{"complete", `{"status":"SUCCESS","taskId":"125","results":[{"outputType":"MP4","url":"https://example.com/file.mp4"}],"usage":{"thirdPartyConsumeMoney":"0.22"}}`, "success", "", time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := &grokMediaContentUpstreamStub{response: grokMediaContentStatusResponse(tc.body)}
			store := &rhWorkerStore{}
			r := NewRHVideoRuntime(&OpenAIGatewayService{accountRepo: rhWorkerRepo{}, httpUpstream: up}, store, nil)
			err := r.poll(context.Background(), &RHVideoTask{ID: "rhv_one", AccountID: 9, UpstreamID: "125", CreatedAt: time.Now().Add(-tc.age)})
			require.NoError(t, err)
			require.Equal(t, tc.transition, store.transition)
			require.Equal(t, tc.code, store.code)
			require.Len(t, up.requests, 1)
			if store.transition == "success" {
				require.Equal(t, 0.22, store.usd)
				require.Equal(t, "https://example.com/file.mp4", store.url)
			}
		})
	}
}
func TestRHVideoRecoveryUsesSavedReceipt(t *testing.T) {
	store := &rhWorkerStore{}
	r := NewRHVideoRuntime(&OpenAIGatewayService{}, store, nil)
	err := r.poll(context.Background(), &RHVideoTask{ID: "rhv_one", Status: "review", ErrorCode: "insufficient_settlement_balance", VideoURL: "https://example.org/recovered.mp4", CostUSD: 4.25})
	require.NoError(t, err)
	require.Equal(t, "success", store.transition)
	require.Equal(t, 4.25, store.usd)
}
func TestRHVideoOnlyExplicitLists(t *testing.T) {
	g := &Group{Platform: PlatformOpenAI, ModelAllowlist: GroupModelAllowlist{Enabled: true}}
	require.Len(t, rhVideoModels, 7)
	for m, id := range rhVideoModels {
		_, ok := rhVideoModelLimits(id)
		require.True(t, ok, id)
		g.ModelAllowlist.Models = append(g.ModelAllowlist.Models, m)
		require.True(t, IsRHVideoGroup(g))
	}
	g.ModelAllowlist.Models = append(g.ModelAllowlist.Models, "*")
	require.False(t, IsRHVideoGroup(g))
	g.ModelAllowlist.Models = []string{"rh-seedance-2.0-mini"}
	g.ModelAllowlist.Enabled = false
	require.False(t, IsRHVideoGroup(g))
}
