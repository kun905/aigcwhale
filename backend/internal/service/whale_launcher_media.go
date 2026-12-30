package service

import (
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

// The origin is part of the launcher protocol, never derived from Host, proxy
// headers, a caller-supplied upload target or a third-party image service.
const launcherMediaPath = "/api/v1/launcher/video-material"
const launcherMediaURL = "https://sub.aigcwhale.top" + launcherMediaPath + "?token="

var (
	ErrLauncherMediaInput       = errors.New("invalid launcher media")
	ErrLauncherMediaMode        = errors.New("launcher upload mode changed")
	ErrLauncherMediaLimited     = errors.New("launcher media capacity exceeded")
	ErrLauncherMediaUnavailable = errors.New("launcher media unavailable")
)

type LauncherMediaReceipt struct {
	URL       string `json:"url"`
	SHA256    string `json:"sha256"`
	ExpiresAt int64  `json:"expires_at"`
}

// Local uploads require a second, independent opt-in. With no upload scope,
// ordinary HTTPS references, polling and already-issued reads still work.
func (s *APIKeyService) mediaForDevice(device int64) *launcherMediaStore {
	if !s.videoDeviceAllowed(device) || !s.cfg.LauncherVideo.UploadEnabled {
		return nil
	}
	v := &s.cfg.LauncherVideo
	if _, listed := v.UploadDeviceIDs[device]; !listed && !v.UploadAllDevices {
		return nil
	}
	return s.launcherMedia
}

func (s *APIKeyService) launcherUploadDevice(ctx context.Context, session string) (LauncherGrant, error) {
	g, u, err := s.loadLauncher(ctx, session, 0)
	if err != nil {
		return LauncherGrant{}, err
	}
	if s.launcherMedia == nil {
		return LauncherGrant{}, ErrLauncherMediaUnavailable
	}
	if s.mediaForDevice(g.KeyID) == nil || u.Balance <= 0 {
		return LauncherGrant{}, ErrLauncherGroup
	}
	b, err := s.videoBinding(ctx, g)
	if err != nil || !b.Enabled {
		return LauncherGrant{}, ErrLauncherGroup
	}
	k, err := s.resolveVideoKey(ctx, g, u, b)
	if err != nil || k.Quota != 0 || k.HasRateLimits() {
		return LauncherGrant{}, ErrLauncherGroup
	}
	return g, nil
}

// Never send the prompt or a local filename. Authorize before consuming any
// bytes, then check again before publishing in case pairing was revoked.
func (s *APIKeyService) UploadLauncherVideoMedia(ctx context.Context, session, mode, kind, contentType string, size int64, body io.Reader) (*LauncherMediaReceipt, error) {
	g, err := s.launcherUploadDevice(ctx, session)
	if err != nil {
		return nil, err
	}
	// Legacy clients never consented to sending material to a third party
	// during estimation. Never reinterpret a missing or stale mode header.
	provider := s.launcherUploadMode()
	if provider == "" {
		return nil, ErrLauncherMediaUnavailable
	}
	if mode != "" && mode != launcherUploadRH {
		return nil, ErrLauncherMediaInput
	}
	if (provider == launcherUploadLocal && mode != "") || (provider == launcherUploadRH && mode != provider) {
		return nil, ErrLauncherMediaMode
	}
	if body == nil || size <= 0 {
		return nil, ErrLauncherMediaInput
	}
	for ext, format := range launcherMediaTypes {
		if format.kind != kind || format.mime != contentType || size > format.maxBytes {
			continue
		}
		entry := launcherMediaEntry{ext: ext, user: g.UserID, device: g.KeyID, size: size}
		group := s.cfg.LauncherVideo.GroupID
		recheck := func() error {
			if ctx.Err() != nil || provider != s.launcherUploadMode() || group != s.cfg.LauncherVideo.GroupID {
				return ErrLauncherMediaUnavailable
			}
			current, err := s.launcherUploadDevice(ctx, session)
			if err != nil {
				return err
			}
			if current.UserID != g.UserID || current.KeyID != g.KeyID {
				return ErrLauncherDenied
			}
			return nil
		}
		if provider == launcherUploadRH {
			return s.launcherMedia.putWithProvider(entry, body, recheck, func(file io.Reader) (string, error) {
				return s.launcherUploader.UploadLauncherMedia(ctx, group, file, size, contentType)
			})
		}
		return s.launcherMedia.put(entry, body, recheck)
	}
	return nil, ErrLauncherMediaInput
}

func validMediaToken(token string) bool {
	return validLauncherSecret(token) && strings.ToLower(token) == token
}

// Only legacy locally hosted files are readable. Official-mode receipts are
// opaque references and must never redirect a browser to the provider.
func (s *APIKeyService) OpenLauncherVideoMedia(token string) (*os.File, string) {
	m := s.launcherMedia
	if m == nil || !validMediaToken(token) {
		return nil, ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.entries[launcherDigest(token)]
	if !ok || m.root == nil || entry.remoteURL != "" || entry.name == "" || entry.expires <= time.Now().Unix() {
		return nil, ""
	}
	st, err := m.root.Lstat(entry.name)
	if err != nil || !st.Mode().IsRegular() || st.Size() != entry.size {
		return nil, ""
	}
	file, err := m.root.Open(entry.name)
	if err != nil {
		return nil, ""
	}
	return file, launcherMediaTypes[entry.ext].mime
}

// Cancellation can reclaim a partial batch even if the user has toggled
// video off. Require the same active account and device, not just the URL.
func (s *APIKeyService) DeleteLauncherVideoMedia(ctx context.Context, session, token string) error {
	g, _, err := s.loadLauncher(ctx, session, 0)
	if err != nil {
		return err
	}
	m := s.launcherMedia
	if m == nil {
		return ErrLauncherMediaUnavailable
	}
	if !validMediaToken(token) {
		return ErrLauncherMediaInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := launcherDigest(token)
	entry, ok := m.entries[key]
	if !ok {
		return nil
	}
	if m.root == nil || entry.pending() || entry.user != g.UserID || entry.device != g.KeyID {
		return ErrLauncherGroup
	}
	m.removeLocked(key, entry)
	return nil
}

// The hosting service is not a general-purpose storage API. Validate material
// ownership, expiry and use (including frames) at quote and at commitment.
func (m *launcherMediaStore) allowed(in *RHVideoInput, user, device int64) bool {
	return m.resolve(in, user, device, false)
}

// Substitution happens only on a private, freshly parsed payload after quote
// verification. Quote calculation and idempotency use the original receipt.
func (m *launcherMediaStore) resolve(in *RHVideoInput, user, device int64, substitute bool) bool {
	if m != nil {
		m.mu.Lock()
		defer m.mu.Unlock()
	}
	now := time.Now().Unix()
	valid := func(kind string, urls ...string) bool {
		for i, raw := range urls {
			if raw == "" {
				continue
			}
			u, err := url.Parse(raw)
			if err != nil {
				return false
			}
			if !strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "sub.aigcwhale.top") || path.Clean(u.Path) != launcherMediaPath {
				continue
			}
			token, ok := strings.CutPrefix(raw, launcherMediaURL)
			if m == nil || !ok || !validMediaToken(token) {
				return false
			}
			entry, ok := m.entries[launcherDigest(token)]
			if m.root == nil || !ok || entry.pending() || entry.user != user || entry.device != device || entry.expires <= now || launcherMediaTypes[entry.ext].kind != kind {
				return false
			}
			if substitute && entry.remoteURL != "" {
				urls[i] = entry.remoteURL
			}
		}
		return true
	}
	p := &in.payload
	frames := []string{p.FirstFrame, p.LastFrame}
	if !valid("image", frames...) || !valid("image", p.ImageURLs...) || !valid("video", p.VideoURLs...) || !valid("audio", p.AudioURLs...) {
		return false
	}
	if substitute {
		p.FirstFrame, p.LastFrame = frames[0], frames[1]
	}
	return true
}
