package service

import (
	"context"
	"errors"
	"net/http"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var (
	ErrLauncherImageConflict = infraerrors.New(http.StatusConflict, "IMAGE_REQUEST_CONFLICT", "this request ID belongs to a different image request")
	ErrLauncherImageReplay   = infraerrors.New(http.StatusConflict, "IMAGE_REQUEST_REPLAY", "image request already submitted; check usage before starting another request")
)

// LauncherImageRequest holds no prompt, media, credentials or provider URL.
type LauncherImageRequest struct {
	ID     string
	Digest string
}

// The ledger commits before upstream execution and never accepts media.
type LauncherImageRequestStore interface {
	ClaimLauncherImageRequest(ctx context.Context, owner ImageTaskOwner, request LauncherImageRequest, taskID string) (id string, claimed bool, err error)
	LookupLauncherImageRequest(ctx context.Context, owner ImageTaskOwner, requestID string) (taskID string, digest string, err error)
}

func (s *ImageTaskService) LauncherImagesReady() bool {
	return s != nil && s.launcherRequests != nil
}

// WithLauncherRequests sets up the durable ledger once during assembly.
func (s *ImageTaskService) WithLauncherRequests(store LauncherImageRequestStore) *ImageTaskService {
	s.launcherRequests = store
	return s
}

// ReserveLauncherImage writes only the migration-255 metadata. A replay must
// never dispatch again, even if the original response was lost or invalid.
func (s *ImageTaskService) ReserveLauncherImage(ctx context.Context, owner ImageTaskOwner, req LauncherImageRequest) error {
	if !s.LauncherImagesReady() {
		return ErrImageTaskUnavailable
	}
	_, claimed, err := s.launcherRequests.ClaimLauncherImageRequest(ctx, owner, req, s.newRecord(owner).ID)
	if errors.Is(err, ErrLauncherImageConflict) {
		return ErrLauncherImageConflict
	}
	if err != nil {
		return ErrImageTaskUnavailable.WithCause(err)
	}
	if !claimed {
		return ErrLauncherImageReplay
	}
	return nil
}
