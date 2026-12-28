package repository

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

var _ service.LauncherRepository = (*apiKeyRepository)(nil)

func (r *apiKeyRepository) CreateLauncherDevice(ctx context.Context, key *service.APIKey, grant service.LauncherGrant, until time.Time) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	exec := tx.Client()
	if err = (&apiKeyRepository{client: exec, sql: exec}).Create(ctx, key); err != nil {
		return err
	}
	// A replay cannot leave a spare API key behind.
	result, err := exec.ExecContext(ctx, `INSERT INTO whale_launcher_devices
        (id,user_id,api_key_id,token_version,exchange_until,expires_at)
        SELECT $1,$2,$3,$4,$5::timestamptz,$6 WHERE $5::timestamptz>NOW()
        ON CONFLICT (id) DO NOTHING`, grant.ID, grant.UserID, key.ID, grant.Version, until, grant.ExpiresAt)
	if err != nil {
		return err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return service.ErrLauncherDenied
	}
	return tx.Commit()
}

func (r *apiKeyRepository) ExchangeLauncherDevice(ctx context.Context, id, hash string) (bool, error) {
	res, err := r.sql.ExecContext(ctx, `UPDATE whale_launcher_devices SET session_hash=$2, last_used_at=NOW()
        WHERE id=$1 AND revoked_at IS NULL AND session_hash IS NULL
        AND exchange_until>NOW() AND expires_at>NOW()`, id, hash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (r *apiKeyRepository) LauncherGrant(ctx context.Context, digest string, keyID int64) (service.LauncherGrant, error) {
	var g service.LauncherGrant
	clause := "d.session_hash=$1"
	var arg any = digest
	if keyID > 0 {
		clause = "d.api_key_id=$1"
		arg = keyID
	}
	rows, err := r.sql.QueryContext(ctx, `SELECT d.id,d.user_id,d.api_key_id,d.token_version,d.expires_at,k.key,d.image_enabled,d.video_enabled,d.video_api_key_id IS NOT NULL
        FROM whale_launcher_devices d JOIN api_keys k ON k.id=d.api_key_id AND k.user_id=d.user_id
        WHERE d.revoked_at IS NULL AND d.session_hash IS NOT NULL AND d.expires_at>NOW()
        AND k.deleted_at IS NULL AND `+clause, arg)
	if err != nil {
		return g, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return g, err
		}
		return g, service.ErrLauncherDenied
	}
	err = rows.Scan(&g.ID, &g.UserID, &g.KeyID, &g.Version, &g.ExpiresAt, &g.BillingKey, &g.ImageEnabled, &g.VideoEnabled, &g.VideoBound)
	return g, err
}

func (r *apiKeyRepository) LauncherDevices(ctx context.Context, uid int64) ([]service.LauncherDevice, error) {
	rows, err := r.sql.QueryContext(ctx, `SELECT k.id,k.name,COALESCE(g.name,''),d.created_at,d.expires_at,d.last_used_at,d.session_hash IS NOT NULL,
        d.video_enabled AND v.id IS NOT NULL AND k.status IN ('active','quota_exhausted') AND (k.expires_at IS NULL OR k.expires_at>NOW()),
        d.image_enabled AND i.id IS NOT NULL AND k.status IN ('active','quota_exhausted') AND (k.expires_at IS NULL OR k.expires_at>NOW())
        FROM whale_launcher_devices d JOIN api_keys k ON k.id=d.api_key_id AND k.user_id=d.user_id
        LEFT JOIN api_keys i ON i.id=d.image_api_key_id AND i.user_id=d.user_id AND i.deleted_at IS NULL
            AND i.status IN ('active','quota_exhausted') AND (i.expires_at IS NULL OR i.expires_at>NOW()) AND i.key ~ '^aw-device:image:[0-9a-f]{64}$'
        LEFT JOIN api_keys v ON v.id=d.video_api_key_id AND v.user_id=d.user_id AND v.deleted_at IS NULL
            AND v.status='active' AND (v.expires_at IS NULL OR v.expires_at>NOW()) AND v.key ~ '^aw-device:video:[0-9a-f]{64}$'
        LEFT JOIN groups g ON g.id=k.group_id
        WHERE d.user_id=$1 AND d.revoked_at IS NULL AND d.expires_at>NOW() AND k.deleted_at IS NULL
        ORDER BY d.created_at DESC`, uid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	items := make([]service.LauncherDevice, 0)
	for rows.Next() {
		var d service.LauncherDevice
		if err = rows.Scan(&d.KeyID, &d.Name, &d.Group, &d.CreatedAt, &d.ExpiresAt, &d.LastUsedAt, &d.Connected, &d.VideoEnabled, &d.ImageEnabled); err != nil {
			return nil, err
		}
		items = append(items, d)
	}
	return items, rows.Err()
}

func (r *apiKeyRepository) RevokeLauncherDevice(ctx context.Context, uid, keyID int64) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	exec := tx.Client()
	result, err := exec.ExecContext(ctx, `
		UPDATE whale_launcher_devices SET revoked_at=NOW(),session_hash=NULL,
			video_enabled=FALSE, video_epoch=video_epoch+CASE WHEN video_enabled THEN 1 ELSE 0 END,
			image_enabled=FALSE, image_epoch=image_epoch+CASE WHEN image_enabled THEN 1 ELSE 0 END
		WHERE user_id=$1 AND api_key_id=$2 AND revoked_at IS NULL`, uid, keyID)
	if err != nil {
		return err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return service.ErrLauncherDenied
	}
	// A concurrent first enable can commit a media key while the UPDATE waits
	// for the device lock. Use a fresh statement snapshot to see that key too.
	result, err = exec.ExecContext(ctx, `
		UPDATE api_keys k SET status='inactive',updated_at=NOW()
		FROM whale_launcher_devices d WHERE d.user_id=$1 AND d.api_key_id=$2
		AND k.id IN (d.api_key_id, d.image_api_key_id, d.video_api_key_id) AND k.user_id=d.user_id`, uid, keyID)
	if err != nil {
		return err
	}
	if n, e := result.RowsAffected(); e != nil || n < 1 {
		return service.ErrLauncherDenied
	}
	return tx.Commit()
}

func (r *apiKeyRepository) TouchLauncherDevice(ctx context.Context, keyID int64) error {
	res, err := r.sql.ExecContext(ctx, `UPDATE whale_launcher_devices SET last_used_at=NOW()
        WHERE api_key_id=$1 AND revoked_at IS NULL AND expires_at>NOW() AND session_hash IS NOT NULL`, keyID)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return service.ErrLauncherDenied
	}
	return nil
}

func (r *apiKeyRepository) LauncherTodayCost(ctx context.Context, uid int64, since time.Time) (float64, error) {
	rows, err := r.sql.QueryContext(ctx, `SELECT COALESCE(SUM(actual_cost),0) FROM usage_logs WHERE user_id=$1 AND created_at>=$2`, uid, since)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return 0, rows.Err()
	}
	var cost float64
	err = rows.Scan(&cost)
	return cost, err
}
