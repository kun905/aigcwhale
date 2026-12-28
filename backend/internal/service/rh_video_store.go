package service

import (
	"context"
	"errors"
	"time"
)

var (
	ErrRHVideoNotFound    = errors.New("video task not found")
	ErrRHVideoConflict    = errors.New("video task conflict")
	ErrRHVideoLimit       = errors.New("video task concurrency limit reached")
	ErrRHVideoBalance     = errors.New("insufficient balance for video reservation")
	ErrRHVideoUnsupported = errors.New("unsupported video billing configuration")
)

// RHVideoTask contains the billing snapshot and routing identity. Never persist
// the client's input media, prompt or upstream credentials here.
type RHVideoTask struct {
	// Checked in the reservation transaction only. Not sourced from a public request.
	LauncherDeviceID, LauncherEpoch            int64 `json:"-"`
	ID, IdempotencyKey, RequestHash            string
	UserID, APIKeyID, GroupID, AccountID       int64
	Model, UpstreamModel, Resolution           string
	DurationSeconds                            int
	HoldBalance, RateMultiplier, BalancePerUSD float64
	// Only CostUSD is in provider dollars. HoldBalance, TotalCost (before
	// group markup) and ActualCost are all in the site's balance units.
	TotalCost, ActualCost, CostUSD          float64
	Status, UpstreamID, VideoURL, ErrorCode string
	PollAttempts                            int
	CreatedAt, UpdatedAt                    time.Time
}

type RHVideoStore interface {
	// Only the caller that receives created=true may submit a paid request.
	Reserve(ctx context.Context, task *RHVideoTask, userLimit, accountLimit int) (saved *RHVideoTask, created bool, err error)
	Get(ctx context.Context, id string, userID, apiKeyID, groupID int64) (*RHVideoTask, error)
	GetByIdempotencyKey(ctx context.Context, idemKey string, userID, apiKeyID, groupID int64) (*RHVideoTask, error)
	Submitted(ctx context.Context, id, upstreamID string, next time.Time) error
	// Claim returns running polls and payable in-window settlement retries.
	// The latter contain a private URL, never return a leased job to the user.
	Claim(ctx context.Context, limit int, lease time.Duration) ([]*RHVideoTask, error)
	Reschedule(ctx context.Context, id, code string, next time.Time) error
	Succeed(ctx context.Context, id, videoURL string, costUSD float64) error
	// Fail releases a hold only for a definitive rejection or failure.
	Fail(ctx context.Context, id, code string) error
	// Review stops automatic polling without releasing the hold.
	Review(ctx context.Context, id, code string) error
}
