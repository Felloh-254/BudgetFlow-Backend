package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"budgetapp/internal/models"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type AccountsRepository struct {
	db *pgxpool.Pool
}

func NewAccountsRepository(db *pgxpool.Pool) *AccountsRepository {
	return &AccountsRepository{db: db}
}

// NewAccount carries everything needed to create an account row and its
// cached balance.
type NewAccount struct {
	Name           string
	Type           string
	Provider       string
	Lender         string
	SystemKey      string // set for accounts the app manages (Fuliza, M-Shwari)
	AccountNumber  *string
	InitialBalance float64 // negative for loans (money owed)
	Currency       string
}

const accountSelect = `
	SELECT a.id, a.user_id, a.name, a.type, COALESCE(a.provider, ''), COALESCE(a.lender, ''),
	       COALESCE(a.system_key, ''), a.account_number, ab.balance, ab.reported_balance, ab.reported_at,
	       a.created_at, a.updated_at, a.currency,
	       COALESCE((SELECT SUM(fb.balance) FROM fundraisers f
	                 JOIN account_balances fb ON fb.account_id = f.account_id
	                 WHERE f.held_in_account_id = a.id), 0) AS held_balance
	FROM accounts a
	LEFT JOIN account_balances ab ON ab.account_id = a.id`

func scanAccount(row interface{ Scan(dest ...any) error }) (*models.Account, error) {
	var a models.Account
	var balance, reported sql.NullFloat64
	var reportedAt sql.NullTime
	if err := row.Scan(&a.ID, &a.UserID, &a.Name, &a.Type, &a.Provider, &a.Lender, &a.SystemKey,
		&a.AccountNumber, &balance, &reported, &reportedAt, &a.CreatedAt, &a.UpdatedAt, &a.Currency, &a.HeldBalance); err != nil {
		return nil, err
	}
	if balance.Valid {
		a.Balance = balance.Float64
	}
	if reported.Valid {
		v := reported.Float64
		a.ReportedBalance = &v
	}
	if reportedAt.Valid {
		t := reportedAt.Time
		a.ReportedAt = &t
	}
	return &a, nil
}

// CreateAccount creates an account and initializes its balance record.
// Loan accounts are allowed to hold a negative balance.
func (r *AccountsRepository) CreateAccount(ctx context.Context, userID int, in NewAccount) (*models.Account, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var id int
	err = tx.QueryRow(ctx,
		`INSERT INTO accounts (user_id, name, type, provider, lender, system_key, account_number, currency)
		 VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), NULLIF($6, ''), $7, $8)
		 RETURNING id`,
		userID, in.Name, in.Type, in.Provider, in.Lender, in.SystemKey, in.AccountNumber, in.Currency,
	).Scan(&id)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDuplicateSystemAccount
		}
		return nil, err
	}

	if _, err = tx.Exec(ctx,
		`INSERT INTO account_balances (account_id, balance, version, allow_negative)
		 VALUES ($1, $2, 1, $3)`,
		id, in.InitialBalance, in.Type == "loan",
	); err != nil {
		return nil, err
	}

	a, err := scanAccount(tx.QueryRow(ctx, accountSelect+` WHERE a.id = $1`, id))
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return a, nil
}

// ErrDuplicateSystemAccount is returned when a system-managed account with
// the same key already exists (a concurrent request created it first).
var ErrDuplicateSystemAccount = errors.New("system account already exists")

// ListAccountsByUser retrieves all accounts with their current balance.
func (r *AccountsRepository) ListAccountsByUser(ctx context.Context, userID int) ([]models.Account, error) {
	// Fundraiser accounts are managed from the fundraiser, not the personal list.
	rows, err := r.db.Query(ctx, accountSelect+` WHERE a.user_id = $1 AND a.type <> 'fundraiser' ORDER BY a.created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	accounts := []models.Account{}
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, *a)
	}
	return accounts, rows.Err()
}

// GetAccountByID retrieves a single account by ID. Returns nil, nil when absent.
func (r *AccountsRepository) GetAccountByID(ctx context.Context, accountID, userID int) (*models.Account, error) {
	a, err := scanAccount(r.db.QueryRow(ctx, accountSelect+` WHERE a.id = $1 AND a.user_id = $2`, accountID, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

// FindBySystemKey returns the app-managed account with this key, or nil.
func (r *AccountsRepository) FindBySystemKey(ctx context.Context, userID int, key string) (*models.Account, error) {
	a, err := scanAccount(r.db.QueryRow(ctx, accountSelect+` WHERE a.user_id = $1 AND a.system_key = $2`, userID, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

// FindLoanByLender returns the user's loan account for a lender, or nil.
func (r *AccountsRepository) FindLoanByLender(ctx context.Context, userID int, lender string) (*models.Account, error) {
	a, err := scanAccount(r.db.QueryRow(ctx,
		accountSelect+` WHERE a.user_id = $1 AND a.type = 'loan' AND a.lender = $2 ORDER BY a.id LIMIT 1`,
		userID, lender))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

// ListByProvider returns the user's accounts for a mobile money provider.
func (r *AccountsRepository) ListByProvider(ctx context.Context, userID int, provider string) ([]models.Account, error) {
	rows, err := r.db.Query(ctx, accountSelect+` WHERE a.user_id = $1 AND a.provider = $2 ORDER BY a.id`, userID, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// SetReportedBalance records the latest balance the provider reported, only
// if it is newer than the one already stored.
func (r *AccountsRepository) SetReportedBalance(ctx context.Context, accountID int, balance float64, at time.Time, ref string) error {
	_, err := r.db.Exec(ctx,
		`UPDATE account_balances
		 SET reported_balance = $2, reported_at = $3, reported_ref = $4
		 WHERE account_id = $1 AND (reported_at IS NULL OR reported_at <= $3)`,
		accountID, balance, at, ref,
	)
	return err
}

// ClearReportedBalance forgets a reported balance that is no longer accurate.
func (r *AccountsRepository) ClearReportedBalance(ctx context.Context, accountID int) error {
	_, err := r.db.Exec(ctx,
		`UPDATE account_balances SET reported_balance = NULL, reported_at = NULL, reported_ref = NULL WHERE account_id = $1`,
		accountID)
	return err
}

// ExistsForUser checks if an account belongs to a user.
func (r *AccountsRepository) ExistsForUser(ctx context.Context, accountID, userID int) (bool, error) {
	var exists bool
	err := r.db.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM accounts WHERE id = $1 AND user_id = $2)`,
		accountID, userID,
	).Scan(&exists)
	return exists, err
}

// UpdateAccount updates account metadata. Returns nil, nil when absent.
func (r *AccountsRepository) UpdateAccount(ctx context.Context, accountID, userID int, name string, accountType, provider, lender string, accountNumber *string, currency string) (*models.Account, error) {
	tag, err := r.db.Exec(ctx,
		`UPDATE accounts SET name = $1, type = $2, provider = NULLIF($3, ''), lender = NULLIF($4, ''),
		        account_number = $5, currency = $6, updated_at = NOW()
		 WHERE id = $7 AND user_id = $8`,
		name, accountType, provider, lender, accountNumber, currency, accountID, userID,
	)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, nil
	}
	return r.GetAccountByID(ctx, accountID, userID)
}

// DeleteAccount removes an account and its balance record.
func (r *AccountsRepository) DeleteAccount(ctx context.Context, userID int, accountID int) error {
	_, err := r.db.Exec(ctx, `DELETE FROM accounts WHERE id = $1 AND user_id = $2`, accountID, userID)
	return err
}
