package repository

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"budgetapp/internal/models"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MpesaRepository stores ingest rules, the review inbox and settings.
type MpesaRepository struct {
	db *pgxpool.Pool
}

func NewMpesaRepository(db *pgxpool.Pool) *MpesaRepository {
	return &MpesaRepository{db: db}
}

// ---- settings ----

func (r *MpesaRepository) GetSettings(ctx context.Context, userID int) (models.MpesaSettings, error) {
	var s models.MpesaSettings
	err := r.db.QueryRow(ctx, `SELECT mpesa_review_all FROM users WHERE id = $1`, userID).Scan(&s.ReviewAll)
	return s, err
}

func (r *MpesaRepository) SetSettings(ctx context.Context, userID int, s models.MpesaSettings) error {
	_, err := r.db.Exec(ctx, `UPDATE users SET mpesa_review_all = $2 WHERE id = $1`, userID, s.ReviewAll)
	return err
}

// ---- rules ----

const ruleSelect = `SELECT id, match_kind, match_value, action, COALESCE(category, ''), COALESCE(title, ''),
	target_account_id, created_at FROM mpesa_rules`

func scanRule(row interface{ Scan(dest ...any) error }) (*models.MpesaRule, error) {
	var rl models.MpesaRule
	err := row.Scan(&rl.ID, &rl.MatchKind, &rl.MatchValue, &rl.Action, &rl.Category, &rl.Title, &rl.TargetAccountID, &rl.CreatedAt)
	return &rl, err
}

func (r *MpesaRepository) ListRules(ctx context.Context, userID int) ([]models.MpesaRule, error) {
	rows, err := r.db.Query(ctx, ruleSelect+` WHERE user_id = $1 ORDER BY match_value`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.MpesaRule{}
	for rows.Next() {
		rl, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *rl)
	}
	return out, rows.Err()
}

// FindRule returns the rule for (kind, value), or nil.
func (r *MpesaRepository) FindRule(ctx context.Context, userID int, kind, value string) (*models.MpesaRule, error) {
	rl, err := scanRule(r.db.QueryRow(ctx, ruleSelect+` WHERE user_id = $1 AND match_kind = $2 AND match_value = $3`, userID, kind, value))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return rl, err
}

// UpsertRule creates or replaces the rule for (kind, value).
func (r *MpesaRepository) UpsertRule(ctx context.Context, userID int, rl models.MpesaRule) (*models.MpesaRule, error) {
	return scanRule(r.db.QueryRow(ctx,
		`INSERT INTO mpesa_rules (user_id, match_kind, match_value, action, category, title, target_account_id)
		 VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), $7)
		 ON CONFLICT (user_id, match_kind, match_value) DO UPDATE
		 SET action = EXCLUDED.action, category = EXCLUDED.category, title = EXCLUDED.title,
		     target_account_id = EXCLUDED.target_account_id
		 RETURNING id, match_kind, match_value, action, COALESCE(category, ''), COALESCE(title, ''), target_account_id, created_at`,
		userID, rl.MatchKind, rl.MatchValue, rl.Action, rl.Category, rl.Title, rl.TargetAccountID,
	))
}

func (r *MpesaRepository) DeleteRule(ctx context.Context, userID, id int) (bool, error) {
	tag, err := r.db.Exec(ctx, `DELETE FROM mpesa_rules WHERE id = $1 AND user_id = $2`, id, userID)
	return tag.RowsAffected() > 0, err
}

// ---- pending (review inbox) ----

const pendingSelect = `SELECT id, account_id, code, kind, reason, detail, message, occurred_at, created_at FROM mpesa_pending`

func scanPending(row interface{ Scan(dest ...any) error }) (*models.MpesaPending, error) {
	var p models.MpesaPending
	var msg []byte
	if err := row.Scan(&p.ID, &p.AccountID, &p.Code, &p.Kind, &p.Reason, &p.Detail, &msg, &p.OccurredAt, &p.CreatedAt); err != nil {
		return nil, err
	}
	p.Message = json.RawMessage(msg)
	return &p, nil
}

// SavePending inserts or refreshes a pending item. Returns its id.
func (r *MpesaRepository) SavePending(ctx context.Context, userID, accountID int, code, kind, reason, detail string, message any, occurredAt time.Time) (int, error) {
	raw, err := json.Marshal(message)
	if err != nil {
		return 0, err
	}
	var id int
	err = r.db.QueryRow(ctx,
		`INSERT INTO mpesa_pending (user_id, account_id, code, kind, reason, detail, message, occurred_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 ON CONFLICT (user_id, code, kind) DO UPDATE
		 SET reason = EXCLUDED.reason, detail = EXCLUDED.detail, account_id = EXCLUDED.account_id
		 RETURNING id`,
		userID, accountID, code, kind, reason, detail, raw, occurredAt,
	).Scan(&id)
	return id, err
}

// ListPending returns pending items oldest first. reason "" means all.
func (r *MpesaRepository) ListPending(ctx context.Context, userID int, reason string) ([]models.MpesaPending, error) {
	rows, err := r.db.Query(ctx,
		pendingSelect+` WHERE user_id = $1 AND ($2 = '' OR reason = $2) ORDER BY occurred_at, id`,
		userID, reason)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.MpesaPending{}
	for rows.Next() {
		p, err := scanPending(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (r *MpesaRepository) GetPending(ctx context.Context, userID, id int) (*models.MpesaPending, error) {
	p, err := scanPending(r.db.QueryRow(ctx, pendingSelect+` WHERE id = $1 AND user_id = $2`, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

func (r *MpesaRepository) DeletePending(ctx context.Context, userID, id int) (bool, error) {
	tag, err := r.db.Exec(ctx, `DELETE FROM mpesa_pending WHERE id = $1 AND user_id = $2`, id, userID)
	return tag.RowsAffected() > 0, err
}

// DeletePendingByCode removes any pending items for a code (e.g. once the
// same transaction arrives through another path).
func (r *MpesaRepository) DeletePendingByCode(ctx context.Context, userID int, code, kind string) error {
	_, err := r.db.Exec(ctx, `DELETE FROM mpesa_pending WHERE user_id = $1 AND code = $2 AND kind = $3`, userID, code, kind)
	return err
}

// TransactionIDByKey returns the transaction with this idempotency key, or 0.
func (r *MpesaRepository) TransactionIDByKey(ctx context.Context, userID int, key string) (int, error) {
	var id int
	err := r.db.QueryRow(ctx,
		`SELECT id FROM transactions_v2 WHERE user_id = $1 AND idempotency_key = $2`, userID, key).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return id, err
}
