package service

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

const (
	launcherImageBillingPrefix = launcherBillingPrefix + "image:"
	launcherImageAccessPrefix  = "awi1_"
)

var ErrLauncherImageUnavailable = errors.New("launcher image service unavailable")

// LauncherImageBinding is a private DB projection, never a launcher response.
type LauncherImageBinding struct {
	KeyID, Epoch int64
	BillingKey   string `json:"-"`
	Enabled      bool
}

type LauncherImageRepository interface {
	LauncherImageBinding(ctx context.Context, uid, deviceID int64) (LauncherImageBinding, error)
	SetLauncherImage(ctx context.Context, uid, deviceID int64, candidate *APIKey, maxKeys int) (LauncherImageBinding, error)
}

type LauncherImageStatus struct {
	Available  bool     `json:"available"`
	Enabled    bool     `json:"enabled"`
	CanSubmit  bool     `json:"can_submit"`
	CanPoll    bool     `json:"can_poll"`
	GroupID    int64    `json:"group_id,omitempty"`
	GroupName  string   `json:"group_name,omitempty"`
	Models     []string `json:"models,omitempty"`
	Operations []string `json:"operations,omitempty"`
	Billing    string   `json:"billing,omitempty"`
	Mode       string   `json:"mode,omitempty"`
}

func (k *APIKey) IsLauncherImageKey() bool {
	return k != nil && strings.HasPrefix(k.Key, launcherImageBillingPrefix)
}

// An explicit operator allowlist prevents a device selecting an arbitrary
// group just because that group happens to allow image generation.
func launcherImageModels(cfg config.LauncherImageConfig) []string {
	if cfg.GroupID <= 0 || launcherTier(cfg.GroupID) != "" {
		return nil
	}
	seen := map[string]bool{}
	var models []string
	for _, value := range strings.Split(cfg.Models, ",") {
		m := strings.TrimSpace(value)
		switch m {
		case "gpt-image-2", "gpt-image-2.5-sunburst", "gpt-image-2.5-flare",
			"gpt-image-2.6-sunburst", "gpt-image-2.6-flare":
		default:
			return nil
		}
		if !seen[m] {
			models = append(models, m)
			seen[m] = true
		}
	}
	return models
}

// Use only the verified parent device ID. Neither the user ID nor the
// dedicated billing key ID identifies a launcher installation.
func (s *APIKeyService) launcherImageDeviceAllowed(deviceID int64) bool {
	if deviceID <= 0 || s.cfg == nil {
		return false
	}
	// Open enrollment only changes the device scope. Pairing, consent,
	// group authorization and billing checks still run on their usual paths.
	if s.cfg.LauncherImage.AllDevices {
		return true
	}
	_, listed := s.cfg.LauncherImage.DeviceIDs[deviceID]
	return listed
}

func (s *APIKeyService) imageGroupAllowed(ctx context.Context, u *User, g *Group) bool {
	return g != nil && g.ID > 0 && g.ID == s.cfg.LauncherImage.GroupID && launcherTier(g.ID) == "" &&
		g.IsActive() && g.Platform == PlatformOpenAI && g.SubscriptionType == SubscriptionTypeStandard &&
		g.AllowImageGeneration && s.canUserBindGroup(ctx, u, g)
}

func (s *APIKeyService) imageBinding(ctx context.Context, g LauncherGrant) (LauncherImageBinding, error) {
	repo, ok := s.apiKeyRepo.(LauncherImageRepository)
	if !ok {
		return LauncherImageBinding{}, errLauncherUnavailable
	}
	b, err := repo.LauncherImageBinding(ctx, g.UserID, g.KeyID)
	if err != nil {
		if errors.Is(err, ErrLauncherDenied) {
			return LauncherImageBinding{}, ErrLauncherGroup
		}
		return LauncherImageBinding{}, err
	}
	return b, nil
}

// Fetch the current group, user and limits on each call, bypassing the normal
// key cache. Status can still describe a key with an exhausted quota.
func (s *APIKeyService) resolveImageKey(ctx context.Context, g LauncherGrant, u *User, b LauncherImageBinding, read bool) (*APIKey, error) {
	if b.KeyID <= 0 || b.KeyID == g.KeyID || b.Epoch <= 0 || !strings.HasPrefix(b.BillingKey, launcherImageBillingPrefix) ||
		!validLauncherSecret(strings.TrimPrefix(b.BillingKey, launcherImageBillingPrefix)) {
		return nil, ErrLauncherGroup
	}
	k, err := s.apiKeyRepo.GetByKeyForAuth(ctx, b.BillingKey)
	if err != nil {
		return nil, err
	}
	if k == nil || k.ID != b.KeyID || k.UserID != u.ID || k.User == nil || !k.User.IsActive() || k.User.ID != u.ID ||
		k.GroupID == nil || !s.imageGroupAllowed(ctx, u, k.Group) || *k.GroupID != k.Group.ID || k.IsExpired() ||
		(!k.IsActive() && !(read && k.Status == StatusAPIKeyQuotaExhausted)) || (!read && k.IsQuotaExhausted()) {
		return nil, ErrLauncherGroup
	}
	key := *k
	key.Key = b.BillingKey
	key.LauncherImage = true
	key.LauncherImageModels = launcherImageModels(s.cfg.LauncherImage)
	if len(key.LauncherImageModels) == 0 {
		return nil, ErrLauncherGroup
	}
	s.compileAPIKeyIPRules(&key)
	return &key, nil
}

func imageTokenSubject(device int64, b LauncherImageBinding) string {
	return strconv.FormatInt(device, 10) + ":" + strconv.FormatInt(b.KeyID, 10) + ":" + strconv.FormatInt(b.Epoch, 10)
}

// IsLauncherImagePath identifies the two device-only image routes.
func IsLauncherImagePath(path string) bool {
	return path == "/v1/images/generations/local" || path == "/v1/images/edits/local"
}

func (s *APIKeyService) launcherImageCredential(ctx context.Context, token, method, path string) (*APIKey, error) {
	if method != http.MethodPost || !IsLauncherImagePath(path) {
		return nil, ErrAPIKeyNotFound
	}
	if _, err := s.launcherRepo(); err != nil {
		return nil, ErrAPIKeyNotFound
	}
	id, _, err := s.verifyLauncher("image", token, launcherAccessTTL)
	if err != nil {
		return nil, ErrAPIKeyNotFound
	}
	parent, _, ok := strings.Cut(id, ":")
	device, err := strconv.ParseInt(parent, 10, 64)
	if !ok || err != nil || !s.launcherImageDeviceAllowed(device) {
		return nil, ErrAPIKeyNotFound
	}
	g, u, err := s.loadLauncher(ctx, "", device)
	if err != nil {
		return nil, ErrAPIKeyNotFound
	}
	b, err := s.imageBinding(ctx, g)
	if err != nil || !b.Enabled || id != imageTokenSubject(device, b) {
		return nil, ErrAPIKeyNotFound
	}
	key, err := s.resolveImageKey(ctx, g, u, b, false)
	if errors.Is(err, ErrLauncherGroup) {
		return nil, ErrAPIKeyNotFound
	}
	return key, err
}

// No raw API key or parent session is returned.
func (s *APIKeyService) LauncherImageAccess(ctx context.Context, session string) (string, error) {
	g, u, err := s.loadLauncher(ctx, session, 0)
	if err != nil {
		return "", err
	}
	if !s.launcherImageDeviceAllowed(g.KeyID) {
		return "", ErrLauncherGroup
	}
	b, err := s.imageBinding(ctx, g)
	if err != nil {
		return "", err
	}
	if !b.Enabled || u.Balance <= 0 {
		return "", ErrLauncherGroup
	}
	if _, err = s.resolveImageKey(ctx, g, u, b, false); err != nil {
		return "", err
	}
	until := time.Now().Add(launcherAccessTTL)
	if g.ExpiresAt.Before(until) {
		until = g.ExpiresAt
	}
	return launcherImageAccessPrefix + s.signLauncher("image", imageTokenSubject(g.KeyID, b), until), nil
}

// SetLauncherImageEnabled is the only operation allowed to allocate an image
// key. Status and token refresh are intentionally side-effect free.
func (s *APIKeyService) SetLauncherImageEnabled(ctx context.Context, session string, enabled bool) error {
	g, u, err := s.loadLauncher(ctx, session, 0)
	if err != nil {
		return err
	}
	repo, ok := s.apiKeyRepo.(LauncherImageRepository)
	if !ok {
		return errLauncherUnavailable
	}
	var candidate *APIKey
	if enabled {
		if !s.launcherImageDeviceAllowed(g.KeyID) {
			return ErrLauncherGroup
		}
		conf := s.cfg.LauncherImage
		if len(launcherImageModels(conf)) == 0 {
			return ErrLauncherImageUnavailable
		}
		group, err := s.groupRepo.GetByIDLite(ctx, conf.GroupID)
		if err != nil {
			return err
		}
		if !s.imageGroupAllowed(ctx, u, group) {
			return ErrLauncherGroup
		}
		b, err := s.imageBinding(ctx, g)
		if err != nil {
			return err
		}
		candidate = &APIKey{UserID: u.ID, GroupID: &conf.GroupID, Name: "AI Whale · 生图 " + strconv.FormatInt(g.KeyID, 10), Status: StatusActive, ExpiresAt: &g.ExpiresAt}
		if b.KeyID == 0 {
			if err := s.checkAPIKeyCreateLimits(ctx, u.ID); err != nil {
				return err
			}
			marker, err := launcherSecret()
			if err != nil {
				return err
			}
			candidate.Key = launcherImageBillingPrefix + marker
		} else if _, err = s.resolveImageKey(ctx, g, u, b, true); err != nil {
			return err
		}
	}
	_, err = repo.SetLauncherImage(ctx, u.ID, g.KeyID, candidate, s.cfg.APIKeyCreate.MaxActivePerUser)
	if errors.Is(err, ErrLauncherDenied) {
		return ErrLauncherGroup
	}
	return err
}

// Image metadata is optional. Failure here must never invalidate an otherwise
// healthy text device, or provision an image key merely by refreshing status.
func (s *APIKeyService) launcherImageStatus(ctx context.Context, g LauncherGrant, u *User) *LauncherImageStatus {
	result := &LauncherImageStatus{Enabled: g.ImageEnabled}
	if !s.launcherImageDeviceAllowed(g.KeyID) {
		if g.ImageEnabled {
			// Preserve the off switch without exposing group or model details.
			return result
		}
		return nil
	}
	models := launcherImageModels(s.cfg.LauncherImage)
	if len(models) == 0 {
		return result
	}
	b, err := s.imageBinding(ctx, g)
	if err != nil {
		return result
	}
	result.Enabled = b.Enabled
	var group *Group
	if b.KeyID > 0 {
		key, err := s.resolveImageKey(ctx, g, u, b, true)
		if err != nil {
			return result
		}
		group = key.Group
		result.CanSubmit = b.Enabled && key.IsActive() && !key.IsQuotaExhausted() && u.Balance > 0
	} else {
		group, err = s.groupRepo.GetByIDLite(ctx, s.cfg.LauncherImage.GroupID)
		if err != nil || !s.imageGroupAllowed(ctx, u, group) {
			return result
		}
	}
	result.Available = true
	result.GroupID = group.ID
	result.GroupName = group.Name
	result.Models = models
	result.Operations = []string{"generate_image", "edit_image", "get_image_task"}
	result.Billing = "balance"
	result.Mode = "local"
	return result
}
