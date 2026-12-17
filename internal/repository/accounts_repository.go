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
	Name            string
	Type            string
	Provider        string
	Institution     string
	Lender          string
	SystemKey       string // set for accounts the app manages (Fuliza, M-Shwari)
	ParentAccountID *int
	AccountNumber   *string
	InitialBalance  float64 // negative for loans (money owed)
	Currency        string
}

const accountSelect = `
	SELECT a.id, a.user_id, a.name, a.type, COALESCE(a.provider, ''), COALESCE(a.institution, ''), COALESCE(a.lender, ''),
	       COALESCE(a.system_key, ''), a.parent_account_id, a.account_number, ab.balance, ab.reported_balance, ab.reported_at,
	       a.created_at, a.updated_at, a.currency,
	       COALESCE((SELECT SUM(fb.balance) FROM fundraisers f
	                 JOIN account_balances fb ON fb.account_id = f.account_id
	                 WHERE f.held_in_account_id = a.id), 0) AS held_balance,
	       COALESCE((SELECT -SUM(fb.balance) FROM accounts fa
	                 JOIN account_balances fb ON fb.account_id = fa.id
	                 WHERE fa.parent_account_id = a.id AND fa.lender = 'fuliza'), 0) AS fuliza_outstanding
	FROM accounts a
	LEFT JOIN account_balances ab ON ab.account_id = a.id`

func scanAccount(row interface{ Scan(dest ...any) error }) (*models.Account, error) {
	var a models.Account
	var balance, reported sql.NullFloat64
	var reportedAt sql.NullTime
	var parentID sql.NullInt64
	if err := row.Scan(&a.ID, &a.UserID, &a.Name, &a.Type, &a.Provider, &a.Institution, &a.Lender, &a.SystemKey,
		&parentID, &a.AccountNumber, &balance, &reported, &reportedAt, &a.CreatedAt, &a.UpdatedAt, &a.Currency, &a.HeldBalance, &a.FulizaOutstanding); err != nil {
		return nil, err
	}
	if parentID.Valid {
		v := int(parentID.Int64)
		a.ParentAccountID = &v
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
		`INSERT INTO accounts (user_id, name, type, provider, institution, lender, system_key, parent_account_id, account_number, currency)
		 VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, ''), $8, $9, $10)
		 RETURNING id`,
		userID, in.Name, in.Type, in.Provider, in.Institution, in.Lender, in.SystemKey, in.ParentAccountID, in.AccountNumber, in.Currency,
	).Scan(&id)
	if err != nil {
		return nil, accountWriteError(err)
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

// ErrDuplicateAccountNumber is returned when the user already has an account
// with this number at the same institution.
var ErrDuplicateAccountNumber = errors.New("account number already used at this institution")

func accountWriteError(err error) error {
	switch uniqueConstraint(err) {
	case "":
		return err
	case "idx_accounts_user_system_key":
		return ErrDuplicateSystemAccount
	default: // accounts_user_institution_number_unique
		return ErrDuplicateAccountNumber
	}
}

// ListAccountsByUser retrieves all accounts with their current balance.
func (r *AccountsRepository) ListAccountsByUser(ctx context.Context, userID int) ([]models.Account, error) {
	// Fundraiser accounts are managed from the fundraiser, not the personal list.
	rows, err := r.db.Query(ctx, accountSelect+` WHERE a.user_id = $1 AND a.type <> 'fundraiser' AND a.parent_account_id IS NULL ORDER BY a.created_at DESC`, userID)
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return accounts, r.attachLinked(ctx, userID, accounts)
}

// attachLinked adds the balances kept inside each account (Fuliza owed,
// amounts invested in Ziidi, M-Shwari...) to its parent.
func (r *AccountsRepository) attachLinked(ctx context.Context, userID int, accounts []models.Account) error {
	rows, err := r.db.Query(ctx, `
		SELECT a.id, a.parent_account_id, a.name, a.type, COALESCE(ab.balance, 0)
		FROM accounts a
		LEFT JOIN account_balances ab ON ab.account_id = a.id
		WHERE a.user_id = $1 AND a.parent_account_id IS NOT NULL
		ORDER BY a.type, a.name`, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	byID := make(map[int]*models.Account, len(accounts))
	for i := range accounts {
		byID[accounts[i].ID] = &accounts[i]
	}
	for rows.Next() {
		var l models.LinkedBalance
		var parentID int
		if err := rows.Scan(&l.ID, &parentID, &l.Name, &l.Kind, &l.Balance); err != nil {
			return err
		}
		parent := byID[parentID]
		if parent == nil {
			continue
		}
		if l.Kind == "loan" {
			l.Balance = -l.Balance
		}
		if l.Kind == "investment" {
			parent.InvestedBalance += l.Balance
		}
		parent.Linked = append(parent.Linked, l)
	}
	return rows.Err()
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
		accountID, balance, at.Truncate(time.Minute), ref, // SMS times carry no seconds
	)
	return err
}

// BalanceAdjustmentNote marks the one-off transactions older versions posted
// to match the M-Pesa balance.
const BalanceAdjustmentNote = "Matches the balance in your latest M-Pesa SMS"

// AnchorToReported sets an account's balance to the one the provider last
// reported, and returns by how much it moved. The provider's figure is the
// truth; the gap is money from before tracking began or from messages never
// received, so it belongs in the opening balance, not in income or spending.
//
// Money held for fundraisers is kept out, and entries the user typed in
// after the report still count until a newer report covers them.
func (r *AccountsRepository) AnchorToReported(ctx context.Context, accountID int) (float64, error) {
	var moved float64
	err := r.db.QueryRow(ctx, `
		WITH target AS (
			SELECT ab.account_id, ab.balance AS old, GREATEST(0, ab.reported_balance
				- COALESCE((SELECT SUM(fb.balance) FROM fundraisers f
				            JOIN account_balances fb ON fb.account_id = f.account_id
				            WHERE f.held_in_account_id = ab.account_id), 0)
				+ COALESCE((SELECT SUM(le.amount) FROM ledger_entries le
				            JOIN transactions_v2 t ON t.id = le.transaction_id
				            WHERE le.account_id = ab.account_id
				              AND t.source IN ('manual', 'recurring')
				              AND t.note <> $2
				              AND t.created_at > ab.reported_at), 0)) AS new
			FROM account_balances ab
			WHERE ab.account_id = $1 AND ab.reported_balance IS NOT NULL
			FOR UPDATE OF ab
		)
		UPDATE account_balances ab
		SET balance = target.new, version = ab.version + 1, updated_at = now()
		FROM target
		WHERE ab.account_id = target.account_id AND target.new <> target.old
		RETURNING (target.new - target.old)::float8`, accountID, BalanceAdjustmentNote).Scan(&moved)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil // no report yet, or already in step
	}
	return moved, err
}

// RaiseBalance lifts a balance to at least min. Used when M-Pesa confirms a
// payment the app thinks was unaffordable: the money was evidently there.
func (r *AccountsRepository) RaiseBalance(ctx context.Context, accountID int, min float64) error {
	_, err := r.db.Exec(ctx,
		`UPDATE account_balances SET balance = $2, version = version + 1, updated_at = now()
		 WHERE account_id = $1 AND balance < $2`, accountID, min)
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
func (r *AccountsRepository) UpdateAccount(ctx context.Context, accountID, userID int, name string, accountType, provider, institution, lender string, accountNumber *string, currency string) (*models.Account, error) {
	tag, err := r.db.Exec(ctx,
		`UPDATE accounts SET name = $1, type = $2, provider = NULLIF($3, ''), institution = NULLIF($4, ''),
		        lender = NULLIF($5, ''), account_number = $6, currency = $7, updated_at = NOW()
		 WHERE id = $8 AND user_id = $9`,
		name, accountType, provider, institution, lender, accountNumber, currency, accountID, userID,
	)
	if err != nil {
		return nil, accountWriteError(err)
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

// SetOpeningBalance sets the starting balance of an account that has no
// ledger entries yet. It reports false (and changes nothing) once the
// account has any transaction, so history is never rewritten.
func (r *AccountsRepository) SetOpeningBalance(ctx context.Context, accountID int, balance float64) (bool, error) {
	tag, err := r.db.Exec(ctx,
		`UPDATE account_balances SET balance = $2, version = version + 1, updated_at = now()
		 WHERE account_id = $1
		   AND NOT EXISTS (SELECT 1 FROM ledger_entries WHERE account_id = $1)`,
		accountID, balance)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
