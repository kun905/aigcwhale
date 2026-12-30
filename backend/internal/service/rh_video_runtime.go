package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Public IDs are reserved for the overseas gateway. Never derive an upstream URL
// or tariff from client-provided aliases.
var rhVideoModels = map[string]string{
	"rh-seedance-2.0-mini":  "seedance-2.0-global-mini",
	"rh-seedance-2.0-fast":  "seedance-2.0-global-fast",
	"rh-seedance-2.0":       "seedance-2.0-global",
	"rh-seedance-2.5":       "seedance-2.5-global-token",
	"rh-seedance-2.5-flash": "seedance-2.5-flash-global-token",
	"rh-seedance-2.6":       "seedance-2.6-global-token",
	"rh-seedance-2.6-flash": "seedance-2.6-flash-global-token",
}

func IsRHVideoGroup(g *Group) bool {
	if g == nil || g.Platform != PlatformOpenAI || !g.ModelAllowlistEnabled() || len(g.ModelAllowlist.Models) == 0 {
		return false
	}
	for _, m := range g.ModelAllowlist.Models {
		if rhVideoModels[m] == "" {
			return false
		}
	}
	return true
}

func IsRHVideoAccount(a *Account) bool {
	return a != nil && strings.TrimRight(strings.TrimSpace(a.GetCredential("base_url")), "/") == rhVideoBase
}

var ErrRHVideoUnavailable = errors.New("RunningHub video channel unavailable")

type RHVideoRuntime struct {
	store   RHVideoStore
	gateway *OpenAIGatewayService
	keys    *APIKeyService
}

func NewRHVideoRuntime(s *OpenAIGatewayService, store RHVideoStore, keys *APIKeyService) *RHVideoRuntime {
	r := &RHVideoRuntime{gateway: s, store: store, keys: keys}
	s.RHVideo = r
	if keys != nil {
		keys.SetLauncherMediaUploader(r)
	}
	return r
}

func (r *RHVideoRuntime) invalidate(ctx context.Context, userID int64) {
	if r.gateway.billingCacheService != nil {
		if err := r.gateway.billingCacheService.InvalidateUserBalance(ctx, userID); err != nil {
			slog.Warn("rh_video.balance_cache_invalidation_failed", "user_id", userID)
		}
	}
	if r.keys != nil {
		r.keys.InvalidateAuthCacheByUserID(ctx, userID)
	}
}

func (r *RHVideoRuntime) Get(ctx context.Context, k *APIKey, id string) (*RHVideoTask, error) {
	if r == nil || k == nil || k.GroupID == nil || !strings.HasPrefix(id, "rhv_") {
		return nil, ErrRHVideoNotFound
	}
	if request, ok := strings.CutPrefix(id, LauncherVideoLookupPrefix); ok {
		if k.launcherVideo == nil || !k.launcherVideo.readOnly || !videoRequestID.MatchString(request) {
			return nil, ErrRHVideoNotFound
		}
		return r.store.GetByIdempotencyKey(ctx, rhHash([]byte(request)), k.UserID, k.ID, *k.GroupID)
	}
	return r.store.Get(ctx, id, k.UserID, k.ID, *k.GroupID)
}

// Hash the client-provided idempotency key separately. Arbitrary external
// identifiers (including accidental secrets) do not belong in the ledger.
func rhHash(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
func (r *RHVideoRuntime) Replay(ctx context.Context, k *APIKey, idem string, body []byte) (*RHVideoTask, error) {
	if r == nil {
		return nil, ErrRHVideoUnavailable
	}
	if idem == "" {
		return nil, nil
	}
	t, err := r.store.GetByIdempotencyKey(ctx, rhHash([]byte(idem)), k.UserID, k.ID, *k.GroupID)
	if errors.Is(err, ErrRHVideoNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if t.RequestHash != rhHash(body) {
		return nil, ErrRHVideoConflict
	}
	return t, nil
}

// RHVideoBalancePerUSD converts the provider's USD amounts into site balance
// units before applying the group's selling multiplier.
const RHVideoBalancePerUSD = 7

// Estimates affect only the temporary reservation. Never use them as the price.
// Reserve extra input time for reference clips because their duration is unknown.
func rhVideoHold(in *RHVideoInput, rate float64) float64 {
	perSecond, extra := 0.50, 30
	switch in.Model {
	case "seedance-2.0-global-mini":
		perSecond, extra = 0.05, 15
	case "seedance-2.0-global-fast":
		perSecond, extra = 0.08, 15
	case "seedance-2.0-global":
		perSecond, extra = 0.10, 15
	}
	if in.Resolution == "720p" && strings.HasPrefix(in.Model, "seedance-2.0-") {
		perSecond *= 2
	}
	if len(in.payload.VideoURLs) == 0 {
		extra = 0
	}
	return math.Round(float64(in.Seconds+extra)*perSecond*RHVideoBalancePerUSD*rate*1e8) / 1e8
}

func (r *RHVideoRuntime) Create(ctx context.Context, k *APIKey, a *Account, model, idem string, body []byte) (*RHVideoTask, error) {
	if r == nil || !IsRHVideoAccount(a) || !a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedance) {
		return nil, ErrRHVideoUnavailable
	}
	if k == nil || k.User == nil || k.GroupID == nil || !IsRHVideoGroup(k.Group) || !slices.Contains(k.Group.ModelAllowlist.Models, model) || !k.Group.AllowImageGeneration || k.Group.IsSubscriptionType() || k.Group.RateMultiplier <= 0 {
		return nil, ErrRHVideoUnsupported
	}
	if !k.CheckVideoQuote(idem, body) {
		return nil, ErrRHVideoUnsupported
	}
	in, err := ParseRHVideo(body, rhVideoModels[model])
	if err != nil {
		return nil, &GrokMediaInputValidationError{Reason: err.Error()}
	}
	// Verify and bind the caller's original bytes above. Only the parsed
	// upstream payload may contain official download URLs, never the replay
	// hash, quote, log, task record, or response sent back to the launcher.
	if p := k.launcherVideo; p != nil && !p.media.resolve(in, k.UserID, p.device, true) {
		return nil, ErrRHVideoUnsupported
	}
	// Re-read credentials from the selected account; scheduling projections may omit them.
	account, err := r.gateway.accountRepo.GetByID(ctx, a.ID)
	if err != nil || !IsRHVideoAccount(account) || !account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedance) || strings.TrimSpace(account.GetCredential("api_key")) == "" {
		return nil, ErrRHVideoUnavailable
	}
	if _, err = r.gateway.validateUpstreamBaseURL(rhVideoBase); err != nil {
		return nil, ErrRHVideoUnavailable
	}
	t := &RHVideoTask{ID: "rhv_" + uuid.NewString(), RequestHash: rhHash(body), Model: model, UpstreamModel: in.Model,
		UserID: k.UserID, APIKeyID: k.ID, GroupID: *k.GroupID, AccountID: a.ID, DurationSeconds: in.Seconds,
		Resolution: in.Resolution, RateMultiplier: k.Group.RateMultiplier,
		BalancePerUSD: RHVideoBalancePerUSD, HoldBalance: rhVideoHold(in, k.Group.RateMultiplier)}
	if k.launcherVideo != nil {
		t.LauncherDeviceID = k.launcherVideo.device
		t.LauncherEpoch = k.launcherVideo.epoch
	}
	if idem != "" {
		t.IdempotencyKey = rhHash([]byte(idem))
	}
	saved, created, err := r.store.Reserve(ctx, t, k.User.Concurrency, account.Concurrency)
	if err != nil || !created {
		return saved, err
	}
	// Once admitted the upstream may charge us even if the client disconnects.
	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 70*time.Second)
	defer cancel()
	r.invalidate(work, t.UserID)
	res, submitErr := r.gateway.SubmitRHVideo(work, account, in)
	if submitErr != nil {
		saved.Status, saved.ErrorCode = "review", "submission_unconfirmed"
		err = r.store.Review(work, t.ID, saved.ErrorCode)
	} else if res.Status == "failed" || res.Status == "cancelled" {
		saved.Status, saved.ErrorCode = "failed", res.ErrorCode
		err = r.store.Fail(work, t.ID, res.ErrorCode)
		r.invalidate(work, t.UserID)
	} else {
		saved.Status = "running"
		for attempt := 0; attempt < 3; attempt++ {
			err = r.store.Submitted(work, t.ID, res.ID, time.Now().Add(5*time.Second))
			if err == nil {
				break
			}
			if work.Err() != nil {
				break
			}
			time.Sleep(time.Duration(attempt+1) * 150 * time.Millisecond)
		}
	}
	if err != nil || saved.Status == "review" {
		// Always return the local receipt. Retrying the creation would risk double spend.
		slog.Error("rh_video.submission_needs_review", "task_id", t.ID)
		saved.Status, saved.ErrorCode = "review", "submission_unconfirmed"
	}
	return saved, nil
}

// Start is called once by the server. PostgreSQL leases coordinate multiple replicas.
func (r *RHVideoRuntime) Start() func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(3 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			batch, err := r.store.Claim(ctx, 8, 90*time.Second)
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("rh_video.claim_failed")
				}
				continue
			}
			var wg sync.WaitGroup
			for _, t := range batch {
				wg.Go(func() {
					defer func() {
						if recover() != nil {
							slog.Error("rh_video.poll_panic", "task_id", t.ID)
						}
					}()
					job, stop := context.WithTimeout(ctx, 60*time.Second)
					defer stop()
					if err := r.poll(job, t); err != nil && ctx.Err() == nil {
						slog.Error("rh_video.poll_failed", "task_id", t.ID)
					}
				})
			}
			wg.Wait()
		}
	}()
	return func() { cancel(); <-done }
}

func (r *RHVideoRuntime) poll(ctx context.Context, t *RHVideoTask) error {
	if t.Status == "review" && t.ErrorCode == "insufficient_settlement_balance" {
		err := r.store.Succeed(ctx, t.ID, t.VideoURL, t.CostUSD)
		r.invalidate(ctx, t.UserID)
		if errors.Is(err, ErrRHVideoBalance) {
			return nil
		}
		return err
	}
	a, err := r.gateway.accountRepo.GetByID(ctx, t.AccountID)
	var res *RHVideoResult
	if err == nil && IsRHVideoAccount(a) {
		res, err = r.gateway.QueryRHVideo(ctx, a, t.UpstreamID)
	}
	code := "query_unavailable"
	if err == nil && res != nil {
		switch res.Status {
		case "failed", "cancelled":
			err = r.store.Fail(ctx, t.ID, res.ErrorCode)
			r.invalidate(ctx, t.UserID)
			return err
		case "succeeded":
			if res.USD != nil && *res.USD > 0 && res.URL != "" {
				err = r.store.Succeed(ctx, t.ID, res.URL, *res.USD)
				r.invalidate(ctx, t.UserID)
				if errors.Is(err, ErrRHVideoBalance) {
					slog.Warn("rh_video.settlement_needs_review", "task_id", t.ID)
					return nil
				}
				return err
			}
			code = "missing_cost"
		case "queued", "running":
			code = ""
		}
	}
	if time.Since(t.CreatedAt) >= 24*time.Hour {
		slog.Warn("rh_video.polling_needs_review", "task_id", t.ID)
		return r.store.Review(ctx, t.ID, "poll_timeout")
	}
	delay := time.Duration(min(60, 5+2*t.PollAttempts)) * time.Second
	return r.store.Reschedule(ctx, t.ID, code, time.Now().Add(delay))
}
