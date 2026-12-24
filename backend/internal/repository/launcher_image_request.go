package repository

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

var _ service.LauncherImageRequestStore = (*apiKeyRepository)(nil)

func (r *apiKeyRepository) ClaimLauncherImageRequest(ctx context.Context, owner service.ImageTaskOwner, request service.LauncherImageRequest, taskID string, save func() error) (string, bool, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Client().ExecContext(ctx, `INSERT INTO whale_launcher_image_requests
		(user_id, api_key_id, request_id, request_digest, task_id)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (user_id, api_key_id, request_id) DO NOTHING`,
		owner.UserID, owner.APIKeyID, request.ID, request.Digest, taskID)
	if err != nil {
		return "", false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return "", false, err
	}
	if n == 0 {
		// A separate statement sees the concurrent winner after ON CONFLICT.
		id, digest, err := lookupLauncherImageRequest(ctx, tx.Client(), owner, request.ID)
		if err != nil {
			return "", false, err
		}
		if digest != request.Digest {
			return "", false, service.ErrLauncherImageConflict
		}
		return id, false, nil
	}
	// Hold the reservation only for the initial cache write. An uncertain
	// commit can leave an orphaned cache record but never two upstream calls.
	if err := save(); err != nil {
		return "", false, err
	}
	if err := tx.Commit(); err != nil {
		return "", false, err
	}
	return taskID, true, nil
}

func (r *apiKeyRepository) LookupLauncherImageRequest(ctx context.Context, owner service.ImageTaskOwner, requestID string) (string, string, error) {
	return lookupLauncherImageRequest(ctx, r.sql, owner, requestID)
}

func lookupLauncherImageRequest(ctx context.Context, db sqlExecutor, owner service.ImageTaskOwner, requestID string) (string, string, error) {
	rows, err := db.QueryContext(ctx, `SELECT task_id, request_digest FROM whale_launcher_image_requests
		WHERE user_id=$1 AND api_key_id=$2 AND request_id=$3`, owner.UserID, owner.APIKeyID, requestID)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", "", err
		}
		return "", "", service.ErrImageTaskNotFound
	}
	var id, digest string
	if err := rows.Scan(&id, &digest); err != nil {
		return "", "", err
	}
	return id, digest, nil
}
