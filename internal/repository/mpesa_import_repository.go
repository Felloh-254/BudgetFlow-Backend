package repository

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"budgetapp/internal/apperr"
	"budgetapp/internal/models"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MpesaImportRepository stores background statement import jobs.
type MpesaImportRepository struct {
	db *pgxpool.Pool
}

func NewMpesaImportRepository(db *pgxpool.Pool) *MpesaImportRepository {
	return &MpesaImportRepository{db: db}
}

const importJobColumns = `id, account_id, status, total, processed, skipped_rows,
	posted, duplicate, review, waiting, ignored, failed, retried, drift::float8,
	COALESCE(error, ''), created_at, updated_at, finished_at`

func scanImportJob(row pgx.Row) (*models.MpesaImportJob, error) {
	var j models.MpesaImportJob
	err := row.Scan(&j.ID, &j.AccountID, &j.Status, &j.Total, &j.Processed, &j.SkippedRows,
		&j.Posted, &j.Duplicate, &j.Review, &j.Waiting, &j.Ignored, &j.Failed, &j.Retried, &j.Drift,
		&j.Error, &j.CreatedAt, &j.UpdatedAt, &j.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &j, err
}

// Create queues a job holding the parsed rows in processing order.
func (r *MpesaImportRepository) Create(ctx context.Context, userID, accountID, skippedRows int, messages any, total int) (*models.MpesaImportJob, error) {
	payload, err := json.Marshal(messages)
	if err != nil {
		return nil, err
	}
	job, err := scanImportJob(r.db.QueryRow(ctx,
		`INSERT INTO mpesa_import_jobs (user_id, account_id, messages, total, skipped_rows)
		 VALUES ($1, $2, $3, $4, $5)
		 RETURNING `+importJobColumns,
		userID, accountID, payload, total, skippedRows))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return nil, apperr.ErrImportInProgress
	}
	return job, err
}

func (r *MpesaImportRepository) Get(ctx context.Context, userID, id int) (*models.MpesaImportJob, error) {
	return scanImportJob(r.db.QueryRow(ctx,
		`SELECT `+importJobColumns+` FROM mpesa_import_jobs WHERE user_id = $1 AND id = $2`, userID, id))
}

// List returns the user's most recent jobs, newest first.
func (r *MpesaImportRepository) List(ctx context.Context, userID, limit int) ([]models.MpesaImportJob, error) {
	rows, err := r.db.Query(ctx,
		`SELECT `+importJobColumns+` FROM mpesa_import_jobs WHERE user_id = $1 ORDER BY id DESC LIMIT $2`,
		userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.MpesaImportJob{}
	for rows.Next() {
		j, err := scanImportJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, rows.Err()
}

// ClaimedImport is a job taken by a worker, with the rows still to process.
type ClaimedImport struct {
	Job      models.MpesaImportJob
	UserID   int
	Messages json.RawMessage
}

// Claim takes the oldest queued job, or a running one whose worker stopped
// sending heartbeats (server restart or crash), and marks it running.
func (r *MpesaImportRepository) Claim(ctx context.Context, staleAfter time.Duration) (*ClaimedImport, error) {
	row := r.db.QueryRow(ctx,
		`UPDATE mpesa_import_jobs SET status = 'running', updated_at = now()
		 WHERE id = (
		     SELECT id FROM mpesa_import_jobs
		     WHERE status = 'queued'
		        OR (status = 'running' AND updated_at < now() - make_interval(secs => $1))
		     ORDER BY id
		     LIMIT 1
		     FOR UPDATE SKIP LOCKED
		 )
		 RETURNING user_id, messages, `+importJobColumns,
		staleAfter.Seconds())
	var c ClaimedImport
	j := &c.Job
	err := row.Scan(&c.UserID, &c.Messages,
		&j.ID, &j.AccountID, &j.Status, &j.Total, &j.Processed, &j.SkippedRows,
		&j.Posted, &j.Duplicate, &j.Review, &j.Waiting, &j.Ignored, &j.Failed, &j.Retried, &j.Drift,
		&j.Error, &j.CreatedAt, &j.UpdatedAt, &j.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// SaveProgress records counters and doubles as the worker's heartbeat.
func (r *MpesaImportRepository) SaveProgress(ctx context.Context, j *models.MpesaImportJob) error {
	_, err := r.db.Exec(ctx,
		`UPDATE mpesa_import_jobs SET processed = $2, posted = $3, duplicate = $4, review = $5,
		     waiting = $6, ignored = $7, failed = $8, updated_at = now()
		 WHERE id = $1 AND status = 'running'`,
		j.ID, j.Processed, j.Posted, j.Duplicate, j.Review, j.Waiting, j.Ignored, j.Failed)
	return err
}

// Finish closes the job and drops the stored rows.
func (r *MpesaImportRepository) Finish(ctx context.Context, j *models.MpesaImportJob) error {
	var errText *string
	if j.Error != "" {
		errText = &j.Error
	}
	_, err := r.db.Exec(ctx,
		`UPDATE mpesa_import_jobs SET status = $2, processed = $3, posted = $4, duplicate = $5,
		     review = $6, waiting = $7, ignored = $8, failed = $9, retried = $10, drift = $11,
		     error = $12, messages = NULL, updated_at = now(), finished_at = now()
		 WHERE id = $1`,
		j.ID, j.Status, j.Processed, j.Posted, j.Duplicate, j.Review, j.Waiting, j.Ignored, j.Failed,
		j.Retried, j.Drift, errText)
	return err
}

// DeleteFinishedBefore removes old finished jobs to keep the table small.
func (r *MpesaImportRepository) DeleteFinishedBefore(ctx context.Context, before time.Time) (int64, error) {
	tag, err := r.db.Exec(ctx,
		`DELETE FROM mpesa_import_jobs WHERE status IN ('done', 'failed') AND finished_at < $1`, before)
	return tag.RowsAffected(), err
}

// Touch is the worker heartbeat while no progress is being saved.
func (r *MpesaImportRepository) Touch(ctx context.Context, id int) error {
	_, err := r.db.Exec(ctx,
		`UPDATE mpesa_import_jobs SET updated_at = now() WHERE id = $1 AND status = 'running'`, id)
	return err
}
