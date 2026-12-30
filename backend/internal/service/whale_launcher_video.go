package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

const (
	launcherVideoBillingPrefix = launcherBillingPrefix + "video:"
	launcherVideoPrefix        = "awv1_"
	LauncherVideoTasks         = "/api/v3/contents/generations/tasks"
	LauncherVideoLookupPrefix  = "rhv_request_"
)

var (
	ErrLauncherVideoInput = errors.New("invalid launcher video request")
	videoRequestID        = regexp.MustCompile(`^[0-9a-f]{32}$`)
	videoReceiptID        = regexp.MustCompile(`^rhv_(?:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|request_[0-9a-f]{32})$`)
)

// A different durable billing row per device and media type. Short-lived
// permits never replace the user/key/group tuple of a submitted video.
type LauncherVideoBinding = LauncherImageBinding
type LauncherVideoRepository interface {
	LauncherVideoBinding(context.Context, int64, int64) (LauncherVideoBinding, error)
	SetLauncherVideo(context.Context, int64, int64, *APIKey, int) (LauncherVideoBinding, error)
}
type LauncherVideoStatus struct {
	Enabled       bool     `json:"enabled"`
	Available     bool     `json:"available"`
	CanSubmit     bool     `json:"can_submit"`
	CanPoll       bool     `json:"can_poll"`
	GroupID       int64    `json:"group_id,omitempty"`
	Models        []string `json:"models,omitempty"`
	Mode          string   `json:"mode"`
	ReferenceMode string   `json:"reference_mode,omitempty"`
	UploadMode    string   `json:"upload_mode,omitempty"`
}
type LauncherVideoQuote struct {
	DeviceID    int64   `json:"device_id"`
	GroupID     int64   `json:"group_id"`
	Model       string  `json:"model"`
	Duration    int     `json:"duration"`
	Resolution  string  `json:"resolution"`
	Ratio       string  `json:"ratio"`
	Audio       bool    `json:"generate_audio"`
	HoldBalance float64 `json:"hold_balance"`
	Balance     float64 `json:"balance"`
	Token       string  `json:"token,omitempty"`
}

// Match the same header forms as gateway authentication. This must run
// before the error logger or request body middleware reads any prompts.
func IsLauncherVideoRequest(h http.Header) bool {
	scheme, credential, ok := strings.Cut(h.Get("Authorization"), " ")
	if ok && strings.EqualFold(scheme, "Bearer") && strings.TrimSpace(credential) != "" {
		return strings.HasPrefix(strings.TrimSpace(credential), launcherVideoPrefix)
	}
	key := h.Get("x-api-key")
	if key == "" {
		key = h.Get("x-goog-api-key")
	}
	return strings.HasPrefix(key, launcherVideoPrefix)
}

func (k *APIKey) IsLauncherVideoKey() bool {
	return k != nil && strings.HasPrefix(k.Key, launcherVideoBillingPrefix)
}
func (s *APIKeyService) videoDeviceAllowed(device int64) bool {
	if s.cfg == nil || device <= 0 || s.cfg.LauncherVideo.GroupID <= 0 {
		return false
	}
	_, listed := s.cfg.LauncherVideo.DeviceIDs[device]
	return listed || s.cfg.LauncherVideo.AllDevices
}
func (s *APIKeyService) videoGroupAllowed(ctx context.Context, u *User, g *Group) bool {
	return g != nil && g.ID > 0 && g.ID == s.cfg.LauncherVideo.GroupID && launcherTier(g.ID) == "" &&
		g.IsActive() && IsRHVideoGroup(g) && g.SubscriptionType == SubscriptionTypeStandard &&
		g.RateMultiplier > 0 && !math.IsInf(g.RateMultiplier, 0) && g.AllowImageGeneration && s.canUserBindGroup(ctx, u, g)
}
func (s *APIKeyService) videoBinding(ctx context.Context, g LauncherGrant) (LauncherVideoBinding, error) {
	repo, ok := s.apiKeyRepo.(LauncherVideoRepository)
	if !ok {
		return LauncherVideoBinding{}, errLauncherUnavailable
	}
	b, err := repo.LauncherVideoBinding(ctx, g.UserID, g.KeyID)
	if errors.Is(err, ErrLauncherDenied) {
		return LauncherVideoBinding{}, ErrLauncherGroup
	}
	return b, err
}
func (s *APIKeyService) resolveVideoKey(ctx context.Context, g LauncherGrant, u *User, b LauncherVideoBinding) (*APIKey, error) {
	if b.KeyID <= 0 || b.Epoch <= 0 || b.KeyID == g.KeyID || !strings.HasPrefix(b.BillingKey, launcherVideoBillingPrefix) ||
		!validLauncherSecret(strings.TrimPrefix(b.BillingKey, launcherVideoBillingPrefix)) {
		return nil, ErrLauncherGroup
	}
	k, err := s.apiKeyRepo.GetByKeyForAuth(ctx, b.BillingKey)
	if err != nil {
		return nil, err
	}
	if k == nil || k.ID != b.KeyID || k.UserID != u.ID || k.User == nil || k.User.ID != u.ID || !k.User.IsActive() ||
		k.GroupID == nil || !s.videoGroupAllowed(ctx, u, k.Group) || *k.GroupID != k.Group.ID || !k.IsActive() || k.IsExpired() {
		return nil, ErrLauncherGroup
	}
	copy := *k
	copy.Key = b.BillingKey
	s.compileAPIKeyIPRules(&copy)
	return &copy, nil
}
func (s *APIKeyService) launcherVideoStatus(ctx context.Context, g LauncherGrant, u *User) *LauncherVideoStatus {
	visible := s.videoDeviceAllowed(g.KeyID)
	// Skip the additional binding lookup for devices outside this rollout.
	if !visible && !g.VideoEnabled && (!g.VideoBound || s.cfg == nil || s.cfg.LauncherVideo.GroupID <= 0) {
		return nil
	}
	result := &LauncherVideoStatus{Enabled: g.VideoEnabled, Mode: "text-v1", ReferenceMode: "url-v1"}
	b, err := s.videoBinding(ctx, g)
	if err != nil {
		return result
	}
	result.Enabled = b.Enabled
	if !visible && b.KeyID == 0 && !b.Enabled {
		return nil
	}
	var group *Group
	if b.KeyID != 0 {
		k, e := s.resolveVideoKey(ctx, g, u, b)
		if e != nil {
			return result
		}
		group = k.Group
		result.CanPoll = true
		result.CanSubmit = visible && b.Enabled && u.Balance > 0 && k.Quota == 0 && !k.HasRateLimits()
		if result.CanSubmit && s.mediaForDevice(g.KeyID) != nil {
			result.UploadMode = s.launcherUploadMode()
		}
	} else {
		group, err = s.groupRepo.GetByIDLite(ctx, s.cfg.LauncherVideo.GroupID)
		if err != nil || !s.videoGroupAllowed(ctx, u, group) {
			return result
		}
	}
	result.GroupID = group.ID
	result.Available = visible
	if visible {
		result.Models = slices.Clone(group.ModelAllowlist.Models)
	}
	return result
}

func (s *APIKeyService) SetLauncherVideoEnabled(ctx context.Context, session string, enabled bool) error {
	g, u, err := s.loadLauncher(ctx, session, 0)
	if err != nil {
		return err
	}
	repo, ok := s.apiKeyRepo.(LauncherVideoRepository)
	if !ok {
		return errLauncherUnavailable
	}
	var candidate *APIKey
	if enabled {
		if !s.videoDeviceAllowed(g.KeyID) {
			return ErrLauncherGroup
		}
		gid := s.cfg.LauncherVideo.GroupID
		group, err := s.groupRepo.GetByIDLite(ctx, gid)
		if err != nil {
			return err
		}
		if !s.videoGroupAllowed(ctx, u, group) {
			return ErrLauncherGroup
		}
		b, err := s.videoBinding(ctx, g)
		if err != nil {
			return err
		}
		candidate = &APIKey{UserID: u.ID, GroupID: &gid, Name: "AI Whale · 视频 " + strconv.FormatInt(g.KeyID, 10), Status: StatusActive, ExpiresAt: &g.ExpiresAt}
		if b.KeyID == 0 {
			if err = s.checkAPIKeyCreateLimits(ctx, u.ID); err != nil {
				return err
			}
			marker, e := launcherSecret()
			if e != nil {
				return e
			}
			candidate.Key = launcherVideoBillingPrefix + marker
		} else if _, err = s.resolveVideoKey(ctx, g, u, b); err != nil {
			return err
		}
	}
	_, err = repo.SetLauncherVideo(ctx, u.ID, g.KeyID, candidate, s.cfg.APIKeyCreate.MaxActivePerUser)
	if errors.Is(err, ErrLauncherDenied) {
		return ErrLauncherGroup
	}
	return err
}

// Launcher requests accept the exact schema below. Reference media is limited
// to public HTTP(S) URLs. Local paths, callback fields and arbitrary upstream
// parameters are never accepted.
func videoFields(v gjson.Result, fields ...string) bool {
	if !v.IsObject() {
		return false
	}
	seen := make(map[string]bool)
	valid := true
	v.ForEach(func(key, value gjson.Result) bool {
		name := key.String()
		if !slices.Contains(fields, name) || seen[name] || value.Type == gjson.Null {
			valid = false
			return false
		}
		seen[name] = true
		return true
	})
	return valid && len(seen) == len(fields)
}
func parseLauncherVideo(body []byte) (*RHVideoInput, string, error) {
	if len(body) > 32768 || !utf8.Valid(body) || !json.Valid(body) {
		return nil, "", ErrLauncherVideoInput
	}
	root := gjson.ParseBytes(body)
	if !videoFields(root, "model", "duration", "ratio", "resolution", "generate_audio", "content") || !root.Get("content").IsArray() {
		return nil, "", ErrLauncherVideoInput
	}
	content := root.Get("content").Array()
	textCount := 0
	for _, item := range content {
		if !launcherVideoContentItem(item) {
			return nil, "", ErrLauncherVideoInput
		}
		if item.Get("type").String() == "text" {
			textCount++
		}
	}
	if textCount != 1 {
		return nil, "", ErrLauncherVideoInput
	}
	model := root.Get("model").String()
	in, err := ParseRHVideo(body, rhVideoModels[model])
	if err != nil || in.payload.GenerateAudio == nil || in.payload.Ratio == "" || root.Get("resolution").String() == "" ||
		utf8.RuneCountInString(in.payload.Prompt) > 2000 {
		return nil, "", ErrLauncherVideoInput
	}
	return in, model, nil
}

func launcherVideoContentItem(item gjson.Result) bool {
	if !item.IsObject() {
		return false
	}
	typ := item.Get("type").String()
	allowed := []string{"type"}
	var media string
	switch typ {
	case "text":
		allowed = append(allowed, "text")
	case "image_url":
		allowed = append(allowed, "role", "image_url")
		media = "image_url"
	case "video_url":
		allowed = append(allowed, "role", "video_url")
		media = "video_url"
	case "audio_url":
		allowed = append(allowed, "role", "audio_url")
		media = "audio_url"
	default:
		return false
	}
	seen := make(map[string]bool)
	valid := true
	item.ForEach(func(key, value gjson.Result) bool {
		name := key.String()
		if !slices.Contains(allowed, name) || seen[name] || value.Type == gjson.Null {
			valid = false
			return false
		}
		seen[name] = true
		return true
	})
	if !valid || !seen["type"] {
		return false
	}
	if typ == "text" {
		return seen["text"] && len(seen) == 2
	}
	if !seen[media] || len(seen) < 2 || len(seen) > 3 {
		return false
	}
	return videoFields(item.Get(media), "url")
}

// Quote requests never carry a prompt. For creation the client commits to
// the exact serialized body with a digest. Also bind the visible fields:
// matching a digest supplied by a client must not let it change the price.
func parseVideoEstimate(body []byte) (*RHVideoInput, string, string, error) {
	if len(body) > 32768 || !utf8.Valid(body) || !json.Valid(body) || !launcherVideoEstimateFields(gjson.ParseBytes(body)) {
		return nil, "", "", ErrLauncherVideoInput
	}
	var fields map[string]json.RawMessage
	var commitment string
	if json.Unmarshal(body, &fields) != nil || json.Unmarshal(fields["request_sha256"], &commitment) != nil ||
		commitment != "" && (!validLauncherSecret(commitment) || strings.ToLower(commitment) != commitment) {
		return nil, "", "", ErrLauncherVideoInput
	}
	delete(fields, "request_sha256")
	if raw, ok := fields["content"]; ok {
		var content []rhVideoContent
		if json.Unmarshal(raw, &content) != nil || len(content) == 0 {
			return nil, "", "", ErrLauncherVideoInput
		}
		textCount := 0
		for i := range content {
			if content[i].Type == "text" {
				textCount++
				if content[i].Text != "quote" {
					return nil, "", "", ErrLauncherVideoInput
				}
			}
		}
		if textCount != 1 {
			return nil, "", "", ErrLauncherVideoInput
		}
		// Keep the original JSON. Re-marshalling rhVideoContent would add null
		// fields for media items and fail the strict creation parser.
		fields["content"] = raw
	} else {
		fields["content"] = json.RawMessage(`[{"type":"text","text":"quote"}]`)
	}
	preview, err := json.Marshal(fields)
	if err != nil {
		return nil, "", "", ErrLauncherVideoInput
	}
	input, model, err := parseLauncherVideo(preview)
	return input, model, commitment, err
}

func launcherVideoEstimateFields(v gjson.Result) bool {
	if !v.IsObject() {
		return false
	}
	allowed := map[string]bool{
		"model": true, "duration": true, "resolution": true, "ratio": true,
		"generate_audio": true, "request_sha256": true, "content": true,
	}
	required := map[string]bool{
		"model": true, "duration": true, "resolution": true, "ratio": true,
		"generate_audio": true, "request_sha256": true,
	}
	seen := make(map[string]bool)
	valid := true
	v.ForEach(func(key, value gjson.Result) bool {
		name := key.String()
		if !allowed[name] || seen[name] || value.Type == gjson.Null {
			valid = false
			return false
		}
		seen[name] = true
		return true
	})
	if !valid {
		return false
	}
	for name := range required {
		if !seen[name] {
			return false
		}
	}
	return true
}

func videoQuoteBinding(input *RHVideoInput, model, digest string) string {
	return fmt.Sprintf("%s:%d:%s:%s:%t:%s", model, input.Seconds, input.Resolution, input.payload.Ratio, *input.payload.GenerateAudio, digest)
}

type launcherVideoPermit struct {
	media         *launcherMediaStore
	device, epoch int64
	signature     string
	readOnly      bool
}

// Bind both the advertised hold and the effective rate. Multipliers may change
// between quoting and submitting. The server never trusts a client price.
func videoSubject(device, epoch int64, k *APIKey, hold float64, idem, binding string) string {
	msg := fmt.Sprintf("%d:%d:%d:%d:%d:%g:%g:%s:%s", device, epoch, k.UserID, k.ID, *k.GroupID, k.Group.RateMultiplier, hold, idem, binding)
	digest := sha256.Sum256([]byte(msg))
	return strconv.FormatInt(device, 10) + ":" + base64.RawURLEncoding.EncodeToString(digest[:])
}
func (s *APIKeyService) signVideo(g LauncherGrant, kind, subject string) string {
	until := time.Now().Add(launcherAccessTTL)
	if g.ExpiresAt.Before(until) {
		until = g.ExpiresAt
	}
	return launcherVideoPrefix + s.signLauncher(kind, subject, until)
}

func (s *APIKeyService) LauncherVideoEstimate(ctx context.Context, session, idem string, body []byte) (*LauncherVideoQuote, error) {
	g, u, err := s.loadLauncher(ctx, session, 0)
	if err != nil {
		return nil, err
	}
	if !s.videoDeviceAllowed(g.KeyID) {
		return nil, ErrLauncherGroup
	}
	b, err := s.videoBinding(ctx, g)
	if err != nil || !b.Enabled {
		return nil, ErrLauncherGroup
	}
	k, err := s.resolveVideoKey(ctx, g, u, b)
	if err != nil || k.Quota != 0 || k.HasRateLimits() {
		return nil, ErrLauncherGroup
	}
	in, model, commitment, err := parseVideoEstimate(body)
	if err != nil || !videoRequestID.MatchString(idem) || !s.mediaForDevice(g.KeyID).allowed(in, g.UserID, g.KeyID) {
		return nil, ErrLauncherVideoInput
	}
	if !slices.Contains(k.Group.ModelAllowlist.Models, model) {
		return nil, ErrLauncherGroup
	}
	hold := rhVideoHold(in, k.Group.RateMultiplier)
	if hold <= 0 || math.IsInf(hold, 0) {
		return nil, ErrLauncherGroup
	}
	quote := &LauncherVideoQuote{DeviceID: g.KeyID, GroupID: *k.GroupID, Model: model, Duration: in.Seconds, Resolution: in.Resolution,
		Ratio: in.payload.Ratio, Audio: *in.payload.GenerateAudio, HoldBalance: hold, Balance: u.Balance}
	if commitment != "" && u.Balance >= hold {
		quote.Token = s.signVideo(g, "video-submit", videoSubject(g.KeyID, b.Epoch, k, hold, idem, videoQuoteBinding(in, model, commitment)))
	}
	return quote, nil
}

// Read-only access survives a voluntary stop to new orders, including while
// all available balance is frozen. Revocation of the device still stops it.
func (s *APIKeyService) LauncherVideoReadAccess(ctx context.Context, session string) (string, error) {
	g, u, err := s.loadLauncher(ctx, session, 0)
	if err != nil {
		return "", err
	}
	b, err := s.videoBinding(ctx, g)
	if err != nil {
		return "", err
	}
	k, err := s.resolveVideoKey(ctx, g, u, b)
	if err != nil {
		return "", err
	}
	return s.signVideo(g, "video-read", videoSubject(g.KeyID, b.Epoch, k, 0, "", "")), nil
}

func (s *APIKeyService) launcherVideoCredential(ctx context.Context, token, method, path string) (*APIKey, error) {
	if _, err := s.launcherRepo(); err != nil {
		return nil, ErrAPIKeyNotFound
	}
	read := method == http.MethodGet && strings.HasPrefix(path, LauncherVideoTasks+"/") && videoReceiptID.MatchString(strings.TrimPrefix(path, LauncherVideoTasks+"/"))
	kind := "video-submit"
	if read {
		kind = "video-read"
	} else if method != http.MethodPost || path != LauncherVideoTasks {
		return nil, ErrAPIKeyNotFound
	}
	id, _, err := s.verifyLauncher(kind, token, launcherAccessTTL)
	if err != nil {
		return nil, ErrAPIKeyNotFound
	}
	raw, _, ok := strings.Cut(id, ":")
	device, e := strconv.ParseInt(raw, 10, 64)
	if !ok || e != nil || device <= 0 {
		return nil, ErrAPIKeyNotFound
	}
	g, u, err := s.loadLauncher(ctx, "", device)
	if err != nil {
		return nil, ErrAPIKeyNotFound
	}
	b, err := s.videoBinding(ctx, g)
	if err != nil || !read && (!b.Enabled || !s.videoDeviceAllowed(device)) {
		return nil, ErrAPIKeyNotFound
	}
	k, err := s.resolveVideoKey(ctx, g, u, b)
	if err != nil || read && id != videoSubject(device, b.Epoch, k, 0, "", "") {
		return nil, ErrAPIKeyNotFound
	}
	k.launcherVideo = &launcherVideoPermit{device: device, epoch: b.Epoch, signature: id, readOnly: read, media: s.mediaForDevice(device)}
	return k, nil
}

func (k *APIKey) CheckVideoQuote(idem string, body []byte) bool {
	if k == nil {
		return false
	}
	if !k.IsLauncherVideoKey() {
		return k.launcherVideo == nil
	}
	p := k.launcherVideo
	if p == nil || p.readOnly || k.Group == nil || k.GroupID == nil || !videoRequestID.MatchString(idem) {
		return false
	}
	in, model, err := parseLauncherVideo(body)
	if err != nil || !slices.Contains(k.Group.ModelAllowlist.Models, model) || !p.media.allowed(in, k.UserID, p.device) {
		return false
	}
	return p.signature == videoSubject(p.device, p.epoch, k, rhVideoHold(in, k.Group.RateMultiplier), idem, videoQuoteBinding(in, model, rhHash(body)))
}
