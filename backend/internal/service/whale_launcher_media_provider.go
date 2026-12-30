package service

import (
	"context"
	"io"
	"strings"
)

const (
	launcherUploadLocal = "local-v1"
	launcherUploadRH    = "runninghub-v1"
)

// LauncherMediaUploader forwards validated bytes only. Account selection and
// credentials belong to the configured video group, never the client.
type LauncherMediaUploader interface {
	UploadLauncherMedia(ctx context.Context, groupID int64, file io.Reader, size int64, mimeType string) (string, error)
}

// SetLauncherMediaUploader is wired once during construction, before serving.
func (s *APIKeyService) SetLauncherMediaUploader(uploader LauncherMediaUploader) {
	s.launcherUploader = uploader
}

func (s *APIKeyService) launcherUploadMode() string {
	if s.cfg == nil || !s.cfg.LauncherVideo.UploadEnabled || s.launcherMedia == nil {
		return ""
	}
	switch s.cfg.LauncherVideo.UploadProvider {
	case "", "local":
		return launcherUploadLocal
	case "runninghub":
		if s.launcherUploader != nil {
			return launcherUploadRH
		}
	}
	return ""
}

func (r *RHVideoRuntime) UploadLauncherMedia(ctx context.Context, groupID int64, file io.Reader, size int64, mimeType string) (string, error) {
	if r == nil || r.gateway == nil || r.gateway.accountRepo == nil || groupID <= 0 || ctx.Err() != nil {
		return "", ErrLauncherMediaUnavailable
	}
	// Respect the same scheduling group as the quote. A successful upload
	// returns a bearer-free download URL usable by the selected Seedance model.
	repo := r.gateway.accountRepo
	accounts, err := repo.ListSchedulableByGroupIDAndPlatform(ctx, groupID, PlatformOpenAI)
	if err != nil {
		return "", ErrLauncherMediaUnavailable
	}
	for i := range accounts {
		candidate := &accounts[i]
		if candidate.ID <= 0 || !IsRHVideoAccount(candidate) || !candidate.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedance) {
			continue
		}
		a, err := repo.GetByID(ctx, candidate.ID)
		if err != nil || a == nil || a.ID != candidate.ID || !a.matchesSchedulingGroup(&groupID) ||
			!a.IsSchedulable() || !IsRHVideoAccount(a) || !a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedance) ||
			strings.TrimSpace(a.GetCredential("api_key")) == "" {
			return "", ErrLauncherMediaUnavailable
		}
		// A request might have succeeded despite a timeout. Never send the
		// same bytes to a second account or fall back to the local host.
		return r.gateway.UploadRHVideoMedia(ctx, a, file, size, mimeType)
	}
	return "", ErrLauncherMediaUnavailable
}
