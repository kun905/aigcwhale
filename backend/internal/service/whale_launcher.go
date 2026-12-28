package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
)

// The launcher has no site JWT, shared model key or user-selected API key ID.
// It can manage only the grant proved by its local device session.
const (
	launcherBillingPrefix = "aw-device:"
	launcherAccessPrefix  = "aw1_"
	launcherSessionPrefix = "awdev_"
	launcherPairTTL       = 5 * time.Minute
	launcherAccessTTL     = 5 * time.Minute
	launcherDeviceTTL     = 30 * 24 * time.Hour
)

var (
	ErrLauncherDenied      = errors.New("launcher grant is invalid or expired")
	ErrLauncherPending     = errors.New("waiting for launcher approval")
	ErrLauncherGroup       = errors.New("launcher group unavailable")
	errLauncherUnavailable = errors.New("launcher service unavailable")
)

type LauncherGrant struct {
	VideoBound             bool
	VideoEnabled           bool
	ImageEnabled           bool
	ID                     string
	UserID, KeyID, Version int64
	BillingKey             string
	ExpiresAt              time.Time
}

type LauncherDevice struct {
	VideoEnabled *bool      `json:"video_enabled,omitempty"`
	ImageEnabled bool       `json:"image_enabled"`
	KeyID        int64      `json:"id"`
	Name         string     `json:"name"`
	Group        string     `json:"group"`
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    time.Time  `json:"expires_at"`
	LastUsedAt   *time.Time `json:"last_used_at"`
	Connected    bool       `json:"connected"`
}

type LauncherRepository interface {
	CreateLauncherDevice(context.Context, *APIKey, LauncherGrant, time.Time) error
	ExchangeLauncherDevice(context.Context, string, string) (bool, error)
	LauncherGrant(context.Context, string, int64) (LauncherGrant, error)
	LauncherDevices(context.Context, int64) ([]LauncherDevice, error)
	RevokeLauncherDevice(context.Context, int64, int64) error
	TouchLauncherDevice(context.Context, int64) error
	LauncherTodayCost(context.Context, int64, time.Time) (float64, error)
}

type LauncherGroup struct {
	ID           int64   `json:"id"`
	Name         string  `json:"name"`
	Rate         float64 `json:"rate"`
	Subscription bool    `json:"subscription"`
}

type LauncherStatus struct {
	Video     *LauncherVideoStatus `json:"video,omitempty"`
	Image     *LauncherImageStatus `json:"image,omitempty"`
	Name      string               `json:"name"`
	Email     string               `json:"email"`
	Balance   float64              `json:"balance"`
	Today     float64              `json:"today"`
	GroupID   int64                `json:"group_id"`
	KeyID     int64                `json:"device_id"`
	ExpiresAt time.Time            `json:"expires_at"`
	Groups    []LauncherGroup      `json:"groups"`
	Enabled   bool                 `json:"enabled"`
}

type LauncherPair struct {
	Secret    string `json:"secret"`
	Ticket    string `json:"ticket"`
	Code      string `json:"code"`
	ExpiresIn int    `json:"expires_in"`
}

func launcherSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
func launcherDigest(val string) string {
	sum := sha256.Sum256([]byte(val))
	return hex.EncodeToString(sum[:])
}
func validLauncherSecret(val string) bool {
	if len(val) != 64 {
		return false
	}
	_, err := hex.DecodeString(val)
	return err == nil
}
func (s *APIKeyService) launcherRepo() (LauncherRepository, error) {
	repo, ok := s.apiKeyRepo.(LauncherRepository)
	// Simple mode deliberately omits billing. Never issue or use launcher grants there.
	if !ok || s.cfg == nil || s.cfg.RunMode == config.RunModeSimple || len(s.cfg.JWT.Secret) < 32 {
		return nil, errLauncherUnavailable
	}
	return repo, nil
}
func (s *APIKeyService) launcherMAC(kind, payload string) string {
	mac := hmac.New(sha256.New, []byte(s.cfg.JWT.Secret))
	_, _ = mac.Write([]byte("AIWhale/launcher/v1/" + kind + "/" + payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func (s *APIKeyService) signLauncher(kind, id string, expiry time.Time) string {
	payload := id + "." + strconv.FormatInt(expiry.Unix(), 10)
	return payload + "." + s.launcherMAC(kind, payload)
}
func (s *APIKeyService) verifyLauncher(kind, token string, ttl time.Duration) (string, time.Time, error) {
	if len(token) > 128 {
		return "", time.Time{}, ErrLauncherDenied
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || !hmac.Equal([]byte(s.launcherMAC(kind, parts[0]+"."+parts[1])), []byte(parts[2])) {
		return "", time.Time{}, ErrLauncherDenied
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	now := time.Now()
	if err != nil || exp <= now.Unix() || exp > now.Add(ttl).Unix() {
		return "", time.Time{}, ErrLauncherDenied
	}
	return parts[0], time.Unix(exp, 0), nil
}
func launcherCode(ticket string) string {
	v := strings.ToUpper(launcherDigest(ticket)[:8])
	return v[:4] + "-" + v[4:]
}

// Starting authorization is stateless. Only the browser receives the signed
// challenge, never the polling secret. Binding and consumption are atomic.
func (s *APIKeyService) StartLauncher() (*LauncherPair, error) {
	if _, err := s.launcherRepo(); err != nil {
		return nil, err
	}
	secret, err := launcherSecret()
	if err != nil {
		return nil, err
	}
	ticket := s.signLauncher("pair", launcherDigest(secret), time.Now().Add(launcherPairTTL))
	return &LauncherPair{secret, ticket, launcherCode(ticket), int(launcherPairTTL.Seconds())}, nil
}
func (s *APIKeyService) LauncherPreview(ticket string) (string, error) {
	if _, err := s.launcherRepo(); err != nil {
		return "", err
	}
	id, _, err := s.verifyLauncher("pair", ticket, launcherPairTTL)
	if err != nil || !validLauncherSecret(id) {
		return "", ErrLauncherDenied
	}
	return launcherCode(ticket), nil
}

// Stable AI Whale catalog IDs. Prices, peak multipliers and permissions
// still come from the normal group and billing services.
func launcherTier(id int64) string {
	switch id {
	case 3:
		return "GPT Plus"
	case 6:
		return "GPT Pro"
	case 25:
		return "GPT Pro 200"
	}
	return ""
}

func launcherGroupAllowed(g *Group) bool {
	return g != nil && launcherTier(g.ID) != "" && g.Platform == PlatformOpenAI && g.IsActive()
}

func (s *APIKeyService) launcherGroups(ctx context.Context, uid int64) ([]LauncherGroup, error) {
	groups, err := s.GetAvailableGroups(ctx, uid)
	if err != nil {
		return nil, err
	}
	rates, err := s.GetUserGroupRates(ctx, uid)
	if err != nil {
		return nil, err
	}
	out := make([]LauncherGroup, 0, 3)
	now := time.Now()
	for _, g := range groups {
		if !launcherGroupAllowed(&g) {
			continue
		}
		rate, ok := rates[g.ID]
		if !ok {
			rate = g.RateMultiplier
		}
		out = append(out, LauncherGroup{g.ID, launcherTier(g.ID), rate * g.PeakMultiplierAt(now), g.IsSubscriptionType()})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
func launcherHasGroup(groups []LauncherGroup, id int64) bool {
	for _, g := range groups {
		if g.ID == id && id > 0 {
			return true
		}
	}
	return false
}
func (s *APIKeyService) ApproveLauncher(ctx context.Context, uid int64, ticket string) error {
	repo, err := s.launcherRepo()
	if err != nil {
		return err
	}
	id, until, err := s.verifyLauncher("pair", ticket, launcherPairTTL)
	if err != nil || !validLauncherSecret(id) {
		return ErrLauncherDenied
	}
	u, err := s.userRepo.GetByID(ctx, uid)
	if err != nil || u == nil || !u.IsActive() {
		return ErrLauncherDenied
	}
	if err = s.checkAPIKeyCreateLimits(ctx, uid); err != nil {
		return err
	}
	marker, err := launcherSecret()
	if err != nil {
		return err
	}
	expiry := time.Now().Add(launcherDeviceTTL)
	// Browser consent never chooses a billing group. An unbound device
	// can view its status but cannot get model credentials.
	key := &APIKey{UserID: uid, Name: "AI Whale · Windows " + launcherCode(ticket), Key: launcherBillingPrefix + marker, Status: StatusActive, ExpiresAt: &expiry}
	return repo.CreateLauncherDevice(ctx, key, LauncherGrant{ID: id, UserID: uid, Version: resolvedTokenVersion(u), ExpiresAt: expiry}, until)
}
func (s *APIKeyService) ExchangeLauncher(ctx context.Context, secret string) (string, error) {
	repo, err := s.launcherRepo()
	if err != nil {
		return "", err
	}
	if !validLauncherSecret(secret) {
		return "", ErrLauncherDenied
	}
	token, err := launcherSecret()
	if err != nil {
		return "", err
	}
	ok, err := repo.ExchangeLauncherDevice(ctx, launcherDigest(secret), launcherDigest(token))
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrLauncherPending
	}
	return launcherSessionPrefix + token, nil
}
func (s *APIKeyService) loadLauncher(ctx context.Context, session string, keyID int64) (LauncherGrant, *User, error) {
	repo, err := s.launcherRepo()
	if err != nil {
		return LauncherGrant{}, nil, err
	}
	var digest string
	if keyID == 0 {
		raw, ok := strings.CutPrefix(session, launcherSessionPrefix)
		if !ok || !validLauncherSecret(raw) {
			return LauncherGrant{}, nil, ErrLauncherDenied
		}
		digest = launcherDigest(raw)
	}
	grant, err := repo.LauncherGrant(ctx, digest, keyID)
	if err != nil {
		return LauncherGrant{}, nil, err
	}
	if grant.KeyID <= 0 || grant.UserID <= 0 || !strings.HasPrefix(grant.BillingKey, launcherBillingPrefix) || (keyID != 0 && keyID != grant.KeyID) || !grant.ExpiresAt.After(time.Now()) {
		return LauncherGrant{}, nil, ErrLauncherDenied
	}
	u, err := s.userRepo.GetByID(ctx, grant.UserID)
	if err != nil || u == nil || !u.IsActive() || u.ID != grant.UserID || resolvedTokenVersion(u) != grant.Version {
		return LauncherGrant{}, nil, ErrLauncherDenied
	}
	return grant, u, nil
}
func (s *APIKeyService) LauncherStatus(ctx context.Context, session string) (*LauncherStatus, error) {
	grant, u, err := s.loadLauncher(ctx, session, 0)
	if err != nil {
		return nil, err
	}
	groups, err := s.launcherGroups(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	key, err := s.apiKeyRepo.GetByID(ctx, grant.KeyID)
	if err != nil || key == nil || key.UserID != u.ID || key.Key != grant.BillingKey {
		return nil, ErrLauncherDenied
	}
	repo, _ := s.launcherRepo()
	cost, err := repo.LauncherTodayCost(ctx, u.ID, timezone.StartOfDay(time.Now()))
	if err != nil {
		return nil, err
	}
	email := ""
	if local, domain, ok := strings.Cut(u.Email, "@"); ok && len(local) > 0 {
		email = string([]rune(local)[0]) + "•••@" + domain
	}
	var groupID int64
	if key.GroupID != nil && launcherHasGroup(groups, *key.GroupID) {
		groupID = *key.GroupID
	}
	return &LauncherStatus{Name: u.Username, Email: email, Balance: u.Balance, Today: cost, GroupID: groupID, KeyID: key.ID, ExpiresAt: grant.ExpiresAt, Groups: groups,
		Image:   s.launcherImageStatus(ctx, grant, u),
		Video:   s.launcherVideoStatus(ctx, grant, u),
		Enabled: key.IsActive() && !key.IsExpired() && !key.IsQuotaExhausted() && launcherHasGroup(groups, groupID)}, nil
}
func (s *APIKeyService) SwitchLauncherGroup(ctx context.Context, session string, gid int64) error {
	grant, u, err := s.loadLauncher(ctx, session, 0)
	if err != nil {
		return err
	}
	groups, err := s.launcherGroups(ctx, u.ID)
	if err != nil {
		return err
	}
	if !launcherHasGroup(groups, gid) {
		return ErrLauncherGroup
	}
	// Only the group is mutable here. Never reset status, used costs, limits or expiry.
	_, err = s.Update(ctx, grant.KeyID, u.ID, UpdateAPIKeyRequest{GroupID: &gid})
	return err
}
func (s *APIKeyService) LauncherDevices(ctx context.Context, uid int64) ([]LauncherDevice, error) {
	repo, err := s.launcherRepo()
	if err != nil {
		return nil, err
	}
	devices, err := repo.LauncherDevices(ctx, uid)
	if err != nil {
		return nil, err
	}
	// During the pilot, do not advertise an unavailable toggle to other
	// devices. Keep an enabled binding visible so it can still be revoked.
	for i := range devices {
		d := &devices[i]
		if d.VideoEnabled != nil && !*d.VideoEnabled && !s.videoDeviceAllowed(d.KeyID) {
			d.VideoEnabled = nil
		}
	}
	return devices, nil
}
func (s *APIKeyService) RevokeLauncher(ctx context.Context, uid, keyID int64) error {
	repo, err := s.launcherRepo()
	if err != nil {
		return err
	}
	return repo.RevokeLauncherDevice(ctx, uid, keyID)
}
func (s *APIKeyService) LogoutLauncher(ctx context.Context, session string) error {
	grant, _, err := s.loadLauncher(ctx, session, 0)
	if err != nil {
		return err
	}
	return s.RevokeLauncher(ctx, grant.UserID, grant.KeyID)
}

// Resolve the live billing record even if a different process still has an
// old auth cache after a group change. The normal billing middleware follows.
func (s *APIKeyService) launcherModelKey(ctx context.Context, grant LauncherGrant, u *User) (*APIKey, error) {
	key, err := s.apiKeyRepo.GetByKeyForAuth(ctx, grant.BillingKey)
	if err != nil {
		return nil, fmt.Errorf("launcher billing: %w", err)
	}
	if key == nil || key.ID != grant.KeyID || key.UserID != grant.UserID || key.User == nil || key.User.ID != grant.UserID ||
		key.GroupID == nil || !launcherGroupAllowed(key.Group) || key.Group.ID != *key.GroupID ||
		!s.canUserBindGroup(ctx, u, key.Group) || !key.IsActive() || key.IsExpired() || key.IsQuotaExhausted() {
		return nil, ErrLauncherGroup
	}
	// Request-local flags must not leak between cached objects or devices.
	current := *key
	current.Key = grant.BillingKey
	current.LauncherImageExclusive = grant.ImageEnabled
	s.compileAPIKeyIPRules(&current)
	return &current, nil
}

func (s *APIKeyService) LauncherAccess(ctx context.Context, session string) (string, error) {
	grant, u, err := s.loadLauncher(ctx, session, 0)
	if err != nil {
		return "", err
	}
	if _, err = s.launcherModelKey(ctx, grant, u); err != nil {
		return "", err
	}
	repo, _ := s.launcherRepo()
	if err = repo.TouchLauncherDevice(ctx, grant.KeyID); err != nil {
		return "", err
	}
	until := time.Now().Add(launcherAccessTTL)
	if grant.ExpiresAt.Before(until) {
		until = grant.ExpiresAt
	}
	return launcherAccessPrefix + s.signLauncher("access", strconv.FormatInt(grant.KeyID, 10), until), nil
}

// Resolve at each new HTTP request. Direct use of the device's accounting
// marker is denied in GetByKey, including other protocols and API surfaces.
func (s *APIKeyService) GatewayCredential(ctx context.Context, value, method, path string) (*APIKey, error) {
	if token, ok := strings.CutPrefix(value, launcherVideoPrefix); ok {
		return s.launcherVideoCredential(ctx, token, method, path)
	}
	if token, ok := strings.CutPrefix(value, launcherImageAccessPrefix); ok {
		return s.launcherImageCredential(ctx, token, method, path)
	}
	token, ok := strings.CutPrefix(value, launcherAccessPrefix)
	if !ok {
		return s.GetByKey(ctx, value)
	}
	if _, err := s.launcherRepo(); err != nil {
		return nil, ErrAPIKeyNotFound
	}
	isResponse := method == "POST" && (path == "/v1/responses" || path == "/v1/responses/compact")
	isCatalog := method == "GET" && path == "/v1/models"
	if !isResponse && !isCatalog {
		return nil, ErrAPIKeyNotFound
	}
	id, _, err := s.verifyLauncher("access", token, launcherAccessTTL)
	if err != nil {
		return nil, ErrAPIKeyNotFound
	}
	keyID, err := strconv.ParseInt(id, 10, 64)
	if err != nil || keyID < 1 {
		return nil, ErrAPIKeyNotFound
	}
	grant, u, err := s.loadLauncher(ctx, "", keyID)
	if err != nil {
		return nil, ErrAPIKeyNotFound
	}
	key, err := s.launcherModelKey(ctx, grant, u)
	if errors.Is(err, ErrLauncherGroup) {
		return nil, ErrAPIKeyNotFound
	}
	return key, err
}
