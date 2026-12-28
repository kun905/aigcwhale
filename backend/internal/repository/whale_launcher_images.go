package repository

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/ent/user"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

var _ service.LauncherImageRepository = (*apiKeyRepository)(nil)
var _ service.LauncherVideoRepository = (*apiKeyRepository)(nil)
var launcherVideoMarker = regexp.MustCompile(`^aw-device:video:[0-9a-f]{64}$`)

// One transaction and lock order for both kinds of device-owned billing key.
// Only these two fixed sets of column identifiers exist. No identifier or
// marker pattern comes from the client, environment or database.
type launcherMediaKind bool

const (
	imageBinding launcherMediaKind = false
	videoBinding launcherMediaKind = true
)

func (k launcherMediaKind) columns(stmt string) string {
	if k == videoBinding {
		return strings.ReplaceAll(stmt, "image_", "video_")
	}
	return stmt
}
func (k launcherMediaKind) marker() *regexp.Regexp {
	if k == videoBinding {
		return launcherVideoMarker
	}
	return launcherImageMarker
}

var launcherImageMarker = regexp.MustCompile(`^aw-device:image:[0-9a-f]{64}$`)

type launcherImageState struct {
	service.LauncherImageBinding
	expiresAt time.Time
	groupID   int64
	active    bool
}

func (r *apiKeyRepository) launcherMediaState(ctx context.Context, kind launcherMediaKind, uid, deviceID int64, requireActiveParent bool) (launcherImageState, error) {
	var state launcherImageState
	rows, err := r.sql.QueryContext(ctx, kind.columns(`
		SELECT COALESCE(d.image_api_key_id,0),d.image_enabled,d.image_epoch,d.expires_at,
		       COALESCE(i.key,''), COALESCE(i.group_id,0),
		       COALESCE(i.status IN ('active','quota_exhausted') AND (i.expires_at IS NULL OR i.expires_at>NOW()),false)
		FROM whale_launcher_devices d
		JOIN api_keys k ON k.id=d.api_key_id AND k.user_id=d.user_id
		LEFT JOIN api_keys i ON i.id=d.image_api_key_id AND i.user_id=d.user_id AND i.deleted_at IS NULL
		WHERE d.user_id=$1 AND d.api_key_id=$2 AND d.session_hash IS NOT NULL
		  AND d.revoked_at IS NULL AND d.expires_at>NOW() AND k.deleted_at IS NULL
		  AND k.key ~ '^aw-device:[0-9a-f]{64}$'
		  AND (NOT $3::boolean OR (k.status IN ('active','quota_exhausted')
		       AND (k.expires_at IS NULL OR k.expires_at>NOW())))`), uid, deviceID, requireActiveParent)
	if err != nil {
		return state, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return state, err
		}
		return state, service.ErrLauncherDenied
	}
	err = rows.Scan(&state.KeyID, &state.Enabled, &state.Epoch, &state.expiresAt, &state.BillingKey, &state.groupID, &state.active)
	return state, err
}

func (state launcherImageState) valid(kind launcherMediaKind) bool {
	if state.KeyID == 0 {
		return !state.Enabled && state.Epoch == 0
	}
	return state.Epoch > 0 && state.active && kind.marker().MatchString(state.BillingKey)
}

func (r *apiKeyRepository) LauncherImageBinding(ctx context.Context, uid, deviceID int64) (service.LauncherImageBinding, error) {
	return r.readLauncherMedia(ctx, imageBinding, uid, deviceID)
}
func (r *apiKeyRepository) LauncherVideoBinding(ctx context.Context, uid, deviceID int64) (service.LauncherVideoBinding, error) {
	return r.readLauncherMedia(ctx, videoBinding, uid, deviceID)
}
func (r *apiKeyRepository) readLauncherMedia(ctx context.Context, kind launcherMediaKind, uid, deviceID int64) (service.LauncherImageBinding, error) {
	state, err := r.launcherMediaState(ctx, kind, uid, deviceID, true)
	if err != nil {
		return service.LauncherImageBinding{}, err
	}
	if !state.valid(kind) {
		return service.LauncherImageBinding{}, service.ErrLauncherDenied
	}
	return state.LauncherImageBinding, nil
}

// A non-nil candidate enables the binding. Only the first enable creates a
// billing key. Subsequent transitions invalidate old tokens via image_epoch,
// without writing back the key's status, quota, usage, group or expiry.
func (r *apiKeyRepository) SetLauncherImage(ctx context.Context, uid, deviceID int64, candidate *service.APIKey, maxKeys int) (service.LauncherImageBinding, error) {
	return r.setLauncherMedia(ctx, imageBinding, uid, deviceID, candidate, maxKeys)
}
func (r *apiKeyRepository) SetLauncherVideo(ctx context.Context, uid, deviceID int64, candidate *service.APIKey, maxKeys int) (service.LauncherVideoBinding, error) {
	return r.setLauncherMedia(ctx, videoBinding, uid, deviceID, candidate, maxKeys)
}
func (r *apiKeyRepository) setLauncherMedia(ctx context.Context, kind launcherMediaKind, uid, deviceID int64, candidate *service.APIKey, maxKeys int) (service.LauncherImageBinding, error) {
	var empty service.LauncherImageBinding
	enable := candidate != nil
	if enable && (candidate.UserID != uid || candidate.GroupID == nil || *candidate.GroupID <= 0) {
		return empty, service.ErrLauncherDenied
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return empty, err
	}
	defer func() { _ = tx.Rollback() }()
	exec := tx.Client()
	repo := &apiKeyRepository{client: exec, sql: exec}
	// Read the LEFT JOIN in a second statement so an opener that waits on
	// another transaction sees the newly inserted key at READ COMMITTED.
	rows, err := exec.QueryContext(ctx, `
		SELECT 1 FROM whale_launcher_devices
		WHERE user_id=$1 AND api_key_id=$2 AND revoked_at IS NULL
		FOR UPDATE`, uid, deviceID)
	if err != nil {
		return empty, err
	}
	locked := rows.Next()
	if err := rows.Close(); err != nil {
		return empty, err
	}
	if err := rows.Err(); err != nil {
		return empty, err
	}
	if !locked {
		return empty, service.ErrLauncherDenied
	}
	// A paused chat key must not prevent the owner from turning off a media tool.
	state, err := repo.launcherMediaState(ctx, kind, uid, deviceID, enable)
	if err != nil {
		return empty, err
	}
	if enable && (!state.valid(kind) || state.KeyID != 0 && state.groupID != *candidate.GroupID) {
		return empty, service.ErrLauncherDenied
	}
	if state.Enabled == enable {
		return state.LauncherImageBinding, tx.Commit()
	}
	if enable && state.KeyID == 0 {
		if !kind.marker().MatchString(candidate.Key) || candidate.Status != service.StatusActive {
			return empty, service.ErrLauncherDenied
		}
		if maxKeys > 0 {
			// Serialize the final key-count check across devices of this user.
			if _, err := exec.User.Query().Where(user.IDEQ(uid)).ForUpdate().OnlyID(ctx); err != nil {
				return empty, err
			}
			count, err := repo.CountByUserID(ctx, uid)
			if err != nil {
				return empty, err
			}
			if count >= int64(maxKeys) {
				return empty, service.ErrAPIKeyCountExceeded
			}
		}
		key := *candidate
		key.ExpiresAt = &state.expiresAt
		if err := repo.Create(ctx, &key); err != nil {
			return empty, err
		}
		state.KeyID, state.BillingKey = key.ID, key.Key
	}
	res, err := exec.ExecContext(ctx, kind.columns(`
		UPDATE whale_launcher_devices
		SET image_api_key_id=NULLIF($3::bigint,0), image_enabled=$4, image_epoch=image_epoch+1
		WHERE user_id=$1 AND api_key_id=$2 AND session_hash IS NOT NULL
		  AND revoked_at IS NULL AND expires_at>clock_timestamp()`), uid, deviceID, state.KeyID, enable)
	if err != nil {
		return empty, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return empty, service.ErrLauncherDenied
	}
	state.Epoch++
	state.Enabled = enable
	return state.LauncherImageBinding, tx.Commit()
}
