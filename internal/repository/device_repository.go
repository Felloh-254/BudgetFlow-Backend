package repository

import (
	"context"
	"errors"

	"budgetapp/internal/models"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type DeviceRepository struct {
	db *pgxpool.Pool
}

func NewDeviceRepository(db *pgxpool.Pool) *DeviceRepository {
	return &DeviceRepository{db: db}
}

const deviceCols = `id, name, account_id, created_at, last_seen_at, revoked_at`

func scanDevice(row interface{ Scan(dest ...any) error }) (*models.Device, error) {
	var d models.Device
	err := row.Scan(&d.ID, &d.Name, &d.AccountID, &d.CreatedAt, &d.LastSeenAt, &d.RevokedAt)
	return &d, err
}

func (r *DeviceRepository) Create(ctx context.Context, userID int, name, tokenHash string, accountID *int) (*models.Device, error) {
	return scanDevice(r.db.QueryRow(ctx,
		`INSERT INTO devices (user_id, name, token_hash, account_id) VALUES ($1, $2, $3, $4) RETURNING `+deviceCols,
		userID, name, tokenHash, accountID))
}

func (r *DeviceRepository) ListByUser(ctx context.Context, userID int) ([]models.Device, error) {
	rows, err := r.db.Query(ctx, `SELECT `+deviceCols+` FROM devices WHERE user_id = $1 AND revoked_at IS NULL ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (r *DeviceRepository) Revoke(ctx context.Context, userID, id int) (bool, error) {
	tag, err := r.db.Exec(ctx, `UPDATE devices SET revoked_at = now() WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`, id, userID)
	return tag.RowsAffected() > 0, err
}

// Authenticate resolves an active token hash to (userID, device) and
// records when the device was last seen.
func (r *DeviceRepository) Authenticate(ctx context.Context, tokenHash string) (int, *models.Device, error) {
	var userID int
	var d models.Device
	err := r.db.QueryRow(ctx,
		`UPDATE devices SET last_seen_at = now()
		 WHERE token_hash = $1 AND revoked_at IS NULL
		 RETURNING user_id, `+deviceCols, tokenHash,
	).Scan(&userID, &d.ID, &d.Name, &d.AccountID, &d.CreatedAt, &d.LastSeenAt, &d.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	return userID, &d, nil
}
