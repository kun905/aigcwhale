package service

import (
	"context"
	"errors"
	"net/http"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var (
	ErrLauncherImageConflict      = infraerrors.New(http.StatusConflict, "IMAGE_REQUEST_CONFLICT", "this request ID belongs to a different image request")
	ErrLauncherImageResultMissing = infraerrors.New(http.StatusGone, "IMAGE_RESULT_UNAVAILABLE", "original image task no longer available; check usage before submitting another request")
)

// LauncherImageRequest holds no prompt, media, credentials or provider URL.
type LauncherImageRequest struct {
	ID     string
	Digest string
}

// Unlike cached task results, a committed claim must outlive result expiry.
// Only the winner persists an initial task. No upstream call is allowed in save.
type LauncherImageRequestStore interface {
	ClaimLauncherImageRequest(ctx context.Context, owner ImageTaskOwner, request LauncherImageRequest, taskID string, save func() error) (id string, claimed bool, err error)
	LookupLauncherImageRequest(ctx context.Context, owner ImageTaskOwner, requestID string) (taskID string, digest string, err error)
}

// Require both result storage and a durable submission ledger before
// announcing the feature. Existing tasks can still be read without uploads.
func (s *ImageTaskService) LauncherImagesReady() bool {
	if !s.Pollable() || s.launcherRequests == nil {
		return false
	}
	uploader, enabled := s.current()
	return enabled && uploader != nil
}

// WithLauncherRequests sets up the durable ledger once during assembly.
func (s *ImageTaskService) WithLauncherRequests(store LauncherImageRequestStore) *ImageTaskService {
	s.launcherRequests = store
	return s
}

// CreateLauncherImage releases a task for execution only after its reservation commits.
// The replay path never makes a new task, even after loss of the task cache.
func (s *ImageTaskService) CreateLauncherImage(ctx context.Context, owner ImageTaskOwner, req LauncherImageRequest) (*ImageTask, bool, error) {
	if !s.LauncherImagesReady() {
		return nil, false, ErrImageTaskUnavailable
	}
	task := s.newRecord(owner)
	id, claimed, err := s.launcherRequests.ClaimLauncherImageRequest(ctx, owner, req, task.ID, func() error {
		return s.store.Save(ctx, task, s.ttl)
	})
	if err != nil {
		if errors.Is(err, ErrLauncherImageConflict) {
			return nil, false, ErrLauncherImageConflict
		}
		return nil, false, ErrImageTaskUnavailable.WithCause(err)
	}
	if claimed {
		return imageTaskToPublic(task), true, nil
	}
	prev, err := s.getReservedImage(ctx, owner, id)
	return prev, false, err
}

// FindLauncherImage recovers the original task when the 202 response was lost.
func (s *ImageTaskService) FindLauncherImage(ctx context.Context, owner ImageTaskOwner, requestID string) (*ImageTask, error) {
	if !s.Pollable() || s.launcherRequests == nil {
		return nil, ErrImageTaskUnavailable
	}
	id, _, err := s.launcherRequests.LookupLauncherImageRequest(ctx, owner, requestID)
	if errors.Is(err, ErrImageTaskNotFound) {
		return nil, ErrImageTaskNotFound
	}
	if err != nil {
		return nil, ErrImageTaskUnavailable.WithCause(err)
	}
	return s.getReservedImage(ctx, owner, id)
}

func (s *ImageTaskService) getReservedImage(ctx context.Context, owner ImageTaskOwner, id string) (*ImageTask, error) {
	task, err := s.Get(ctx, owner, id)
	if errors.Is(err, ErrImageTaskNotFound) {
		return nil, ErrLauncherImageResultMissing
	}
	return task, err
}
