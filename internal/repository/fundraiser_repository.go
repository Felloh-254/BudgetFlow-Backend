package repository

import (
	"context"
	"errors"
	"time"

	"budgetapp/internal/models"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// FundraiserRepository stores fundraisers, members, pledges, contributions
// and expenses. Money movements themselves live in the ledger
// (transactions_v2 / ledger_entries) and are linked by transaction_id.
type FundraiserRepository struct {
	db *pgxpool.Pool
}

func NewFundraiserRepository(db *pgxpool.Pool) *FundraiserRepository {
	return &FundraiserRepository{db: db}
}

// ErrDuplicateCode is returned when a generated code or slug collides.
var ErrDuplicateCode = errors.New("duplicate code")

const fundCols = `f.id, f.owner_id, f.account_id, f.title, f.description, f.target_amount,
	to_char(f.deadline, 'YYYY-MM-DD'), f.status, f.code, f.public_slug, f.public_enabled,
	f.show_contributor_names, f.collection_method, f.collection_number, f.collection_account,
	f.held_in_account_id, f.sms_capture, f.created_at, f.updated_at`

func scanFund(row interface{ Scan(dest ...any) error }, extra ...any) (*models.Fundraiser, error) {
	var f models.Fundraiser
	dest := []any{&f.ID, &f.OwnerID, &f.AccountID, &f.Title, &f.Description, &f.TargetAmount,
		&f.Deadline, &f.Status, &f.Code, &f.PublicSlug, &f.PublicEnabled, &f.ShowContributorNames,
		&f.CollectionMethod, &f.CollectionNumber, &f.CollectionAccount, &f.HeldInAccountID,
		&f.SMSCapture, &f.CreatedAt, &f.UpdatedAt}
	if err := row.Scan(append(dest, extra...)...); err != nil {
		return nil, err
	}
	return &f, nil
}

// Create inserts the fundraiser and its organizer membership atomically.
func (r *FundraiserRepository) Create(ctx context.Context, f models.Fundraiser) (*models.Fundraiser, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	created, err := scanFund(tx.QueryRow(ctx,
		`INSERT INTO fundraisers (owner_id, account_id, title, description, target_amount, deadline, code,
		   public_slug, collection_method, collection_number, collection_account, held_in_account_id, sms_capture)
		 VALUES ($1, $2, $3, $4, $5, NULLIF($6, '')::date, $7, $8, $9, $10, $11, $12, $13)
		 RETURNING `+fundColsNoAlias(),
		f.OwnerID, f.AccountID, f.Title, f.Description, f.TargetAmount, deref(f.Deadline), f.Code,
		f.PublicSlug, f.CollectionMethod, f.CollectionNumber, f.CollectionAccount, f.HeldInAccountID, f.SMSCapture))
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDuplicateCode
		}
		return nil, err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO fundraiser_members (fundraiser_id, user_id, role) VALUES ($1, $2, 'organizer')`,
		created.ID, f.OwnerID); err != nil {
		return nil, err
	}
	return created, tx.Commit(ctx)
}

func fundColsNoAlias() string {
	return `id, owner_id, account_id, title, description, target_amount,
	to_char(deadline, 'YYYY-MM-DD'), status, code, public_slug, public_enabled,
	show_contributor_names, collection_method, collection_number, collection_account,
	held_in_account_id, sms_capture, created_at, updated_at`
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// GetForUser returns the fundraiser and the caller's role, or nil if the
// user is not a member.
func (r *FundraiserRepository) GetForUser(ctx context.Context, id, userID int) (*models.Fundraiser, error) {
	var role string
	f, err := scanFund(r.db.QueryRow(ctx,
		`SELECT `+fundCols+`, m.role FROM fundraisers f
		 JOIN fundraiser_members m ON m.fundraiser_id = f.id AND m.user_id = $2
		 WHERE f.id = $1`, id, userID), &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f.Role = role
	return f, nil
}

func (r *FundraiserRepository) ListForUser(ctx context.Context, userID int) ([]models.Fundraiser, error) {
	rows, err := r.db.Query(ctx,
		`SELECT `+fundCols+`, m.role FROM fundraisers f
		 JOIN fundraiser_members m ON m.fundraiser_id = f.id AND m.user_id = $1
		 ORDER BY f.status, f.created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.Fundraiser{}
	for rows.Next() {
		var role string
		f, err := scanFund(rows, &role)
		if err != nil {
			return nil, err
		}
		f.Role = role
		out = append(out, *f)
	}
	return out, rows.Err()
}

// ActiveHeldIn returns the owner's active fundraisers whose money is held in
// the given account and that capture SMS.
func (r *FundraiserRepository) ActiveHeldIn(ctx context.Context, ownerID, accountID int) ([]models.Fundraiser, error) {
	rows, err := r.db.Query(ctx,
		`SELECT `+fundCols+` FROM fundraisers f
		 WHERE f.owner_id = $1 AND f.held_in_account_id = $2 AND f.status = 'active' AND f.sms_capture <> 'off'
		 ORDER BY f.id`, ownerID, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.Fundraiser
	for rows.Next() {
		f, err := scanFund(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *f)
	}
	return out, rows.Err()
}

func (r *FundraiserRepository) Update(ctx context.Context, f models.Fundraiser) error {
	_, err := r.db.Exec(ctx,
		`UPDATE fundraisers SET title = $2, description = $3, target_amount = $4,
		   deadline = NULLIF($5, '')::date, status = $6, collection_method = $7, collection_number = $8,
		   collection_account = $9, held_in_account_id = $10, sms_capture = $11, public_enabled = $12,
		   show_contributor_names = $13, updated_at = now()
		 WHERE id = $1`,
		f.ID, f.Title, f.Description, f.TargetAmount, deref(f.Deadline), f.Status, f.CollectionMethod,
		f.CollectionNumber, f.CollectionAccount, f.HeldInAccountID, f.SMSCapture, f.PublicEnabled,
		f.ShowContributorNames)
	return err
}

// Delete removes an empty fundraiser and its ledger account.
func (r *FundraiserRepository) Delete(ctx context.Context, f *models.Fundraiser) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM fundraisers WHERE id = $1`, f.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM accounts WHERE id = $1 AND type = 'fundraiser'`, f.AccountID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *FundraiserRepository) HasMoney(ctx context.Context, id int) (bool, error) {
	var has bool
	err := r.db.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM transactions_v2 WHERE fundraiser_id = $1)`, id).Scan(&has)
	return has, err
}

// ---- members ----

func (r *FundraiserRepository) ListMembers(ctx context.Context, id int) ([]models.FundMember, error) {
	rows, err := r.db.Query(ctx,
		`SELECT u.id, u.name, u.email, m.role, m.added_at FROM fundraiser_members m
		 JOIN users u ON u.id = m.user_id WHERE m.fundraiser_id = $1 ORDER BY (m.role = 'organizer') DESC, m.added_at`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.FundMember{}
	for rows.Next() {
		var m models.FundMember
		if err := rows.Scan(&m.UserID, &m.Name, &m.Email, &m.Role, &m.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (r *FundraiserRepository) AddMember(ctx context.Context, id, userID int, role string) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO fundraiser_members (fundraiser_id, user_id, role) VALUES ($1, $2, $3)
		 ON CONFLICT (fundraiser_id, user_id) DO UPDATE SET role = EXCLUDED.role
		 WHERE fundraiser_members.role <> 'organizer'`, id, userID, role)
	return err
}

func (r *FundraiserRepository) RemoveMember(ctx context.Context, id, userID int) (bool, error) {
	tag, err := r.db.Exec(ctx,
		`DELETE FROM fundraiser_members WHERE fundraiser_id = $1 AND user_id = $2 AND role <> 'organizer'`, id, userID)
	return tag.RowsAffected() > 0, err
}

// ---- pledges ----

func (r *FundraiserRepository) ListPledges(ctx context.Context, id int) ([]models.Pledge, error) {
	rows, err := r.db.Query(ctx,
		`SELECT p.id, p.name, p.phone, p.amount, p.ref, p.note, p.created_at,
		        COALESCE((SELECT SUM(c.amount) FROM fundraiser_contributions c WHERE c.pledge_id = p.id), 0)
		 FROM fundraiser_pledges p WHERE p.fundraiser_id = $1 ORDER BY p.name, p.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.Pledge{}
	for rows.Next() {
		var p models.Pledge
		if err := rows.Scan(&p.ID, &p.Name, &p.Phone, &p.Amount, &p.Ref, &p.Note, &p.CreatedAt, &p.Paid); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *FundraiserRepository) NextPledgeNumber(ctx context.Context, id int) (int, error) {
	var n int
	err := r.db.QueryRow(ctx, `SELECT COUNT(*) + 1 FROM fundraiser_pledges WHERE fundraiser_id = $1`, id).Scan(&n)
	return n, err
}

func (r *FundraiserRepository) CreatePledge(ctx context.Context, id, userID int, p models.Pledge) (int, error) {
	var pid int
	err := r.db.QueryRow(ctx,
		`INSERT INTO fundraiser_pledges (fundraiser_id, name, phone, amount, ref, note, created_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
		id, p.Name, p.Phone, p.Amount, p.Ref, p.Note, userID).Scan(&pid)
	if isUniqueViolation(err) {
		return 0, ErrDuplicateCode
	}
	return pid, err
}

func (r *FundraiserRepository) UpdatePledge(ctx context.Context, id, pledgeID int, p models.Pledge) (bool, error) {
	tag, err := r.db.Exec(ctx,
		`UPDATE fundraiser_pledges SET name = $3, phone = $4, amount = $5, note = $6
		 WHERE id = $2 AND fundraiser_id = $1`, id, pledgeID, p.Name, p.Phone, p.Amount, p.Note)
	return tag.RowsAffected() > 0, err
}

func (r *FundraiserRepository) DeletePledge(ctx context.Context, id, pledgeID int) (bool, error) {
	tag, err := r.db.Exec(ctx, `DELETE FROM fundraiser_pledges WHERE id = $2 AND fundraiser_id = $1`, id, pledgeID)
	return tag.RowsAffected() > 0, err
}

func (r *FundraiserRepository) PledgeExists(ctx context.Context, id, pledgeID int) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM fundraiser_pledges WHERE id = $2 AND fundraiser_id = $1)`, id, pledgeID).Scan(&ok)
	return ok, err
}

// ---- contributions ----

func (r *FundraiserRepository) ListContributions(ctx context.Context, id int) ([]models.Contribution, error) {
	rows, err := r.db.Query(ctx,
		`SELECT c.id, c.transaction_id, c.pledge_id, COALESCE(p.name, ''), COALESCE(c.match_type, ''), c.amount,
		        c.contributor_name, c.phone, c.method, COALESCE(c.mpesa_code, ''), c.account_ref, c.source,
		        c.contributed_at, c.created_at
		 FROM fundraiser_contributions c
		 LEFT JOIN fundraiser_pledges p ON p.id = c.pledge_id
		 WHERE c.fundraiser_id = $1 ORDER BY c.contributed_at DESC, c.id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.Contribution{}
	for rows.Next() {
		var c models.Contribution
		if err := rows.Scan(&c.ID, &c.TransactionID, &c.PledgeID, &c.PledgeName, &c.MatchType, &c.Amount,
			&c.ContributorName, &c.Phone, &c.Method, &c.MpesaCode, &c.AccountRef, &c.Source,
			&c.ContributedAt, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *FundraiserRepository) CreateContribution(ctx context.Context, id, userID int, c models.Contribution) (int, error) {
	var cid int
	err := r.db.QueryRow(ctx,
		`INSERT INTO fundraiser_contributions (fundraiser_id, transaction_id, pledge_id, match_type, amount,
		   contributor_name, phone, method, mpesa_code, account_ref, source, contributed_at, recorded_by)
		 VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6, $7, $8, NULLIF($9, ''), $10, $11, $12, NULLIF($13, 0))
		 RETURNING id`,
		id, c.TransactionID, c.PledgeID, c.MatchType, c.Amount, c.ContributorName, c.Phone, c.Method,
		c.MpesaCode, c.AccountRef, c.Source, c.ContributedAt, userID).Scan(&cid)
	if isUniqueViolation(err) {
		return 0, ErrDuplicateCode
	}
	return cid, err
}

// ContributionTx returns the ledger transaction behind a contribution, or 0.
func (r *FundraiserRepository) ContributionTx(ctx context.Context, id, cid int) (int, error) {
	var txID int
	err := r.db.QueryRow(ctx,
		`SELECT transaction_id FROM fundraiser_contributions WHERE id = $2 AND fundraiser_id = $1`, id, cid).Scan(&txID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return txID, err
}

func (r *FundraiserRepository) ContributionByCode(ctx context.Context, id int, code string) (int, error) {
	var cid int
	err := r.db.QueryRow(ctx,
		`SELECT id FROM fundraiser_contributions WHERE fundraiser_id = $1 AND mpesa_code = $2`, id, code).Scan(&cid)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return cid, err
}

func (r *FundraiserRepository) SetMatch(ctx context.Context, id, cid int, pledgeID *int, matchType string) (bool, error) {
	tag, err := r.db.Exec(ctx,
		`UPDATE fundraiser_contributions SET pledge_id = $3, match_type = NULLIF($4, '')
		 WHERE id = $2 AND fundraiser_id = $1`, id, cid, pledgeID, matchType)
	return tag.RowsAffected() > 0, err
}

// ---- expenses ----

func (r *FundraiserRepository) ListExpenses(ctx context.Context, id int) ([]models.FundExpense, error) {
	rows, err := r.db.Query(ctx,
		`SELECT id, transaction_id, amount, fee, description, paid_to, to_char(spent_on, 'YYYY-MM-DD'),
		        receipt_url, notes, COALESCE(mpesa_code, ''), created_at
		 FROM fundraiser_expenses WHERE fundraiser_id = $1 ORDER BY spent_on DESC, id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.FundExpense{}
	for rows.Next() {
		var e models.FundExpense
		if err := rows.Scan(&e.ID, &e.TransactionID, &e.Amount, &e.Fee, &e.Description, &e.PaidTo, &e.SpentOn,
			&e.ReceiptURL, &e.Notes, &e.MpesaCode, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r *FundraiserRepository) CreateExpense(ctx context.Context, id, userID int, e models.FundExpense) (int, error) {
	var eid int
	err := r.db.QueryRow(ctx,
		`INSERT INTO fundraiser_expenses (fundraiser_id, transaction_id, amount, fee, description, paid_to,
		   spent_on, receipt_url, notes, mpesa_code, recorded_by)
		 VALUES ($1, $2, $3, $4, $5, $6, $7::date, $8, $9, NULLIF($10, ''), NULLIF($11, 0)) RETURNING id`,
		id, e.TransactionID, e.Amount, e.Fee, e.Description, e.PaidTo, e.SpentOn, e.ReceiptURL, e.Notes,
		e.MpesaCode, userID).Scan(&eid)
	return eid, err
}

func (r *FundraiserRepository) ExpenseTx(ctx context.Context, id, eid int) (int, error) {
	var txID int
	err := r.db.QueryRow(ctx,
		`SELECT transaction_id FROM fundraiser_expenses WHERE id = $2 AND fundraiser_id = $1`, id, eid).Scan(&txID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return txID, err
}

// ---- personal transactions that can be moved into a fundraiser ----

// MovableTransaction is a personal transaction the owner may reassign.
type MovableTransaction struct {
	ID          int
	Type        string
	Title       string
	Date        string
	Amount      float64
	Fee         float64
	ExternalRef string
	Key         string
	AccountID   int
	OccurredAt  time.Time
}

func (r *FundraiserRepository) GetMovable(ctx context.Context, ownerID, txID int) (*MovableTransaction, error) {
	var m MovableTransaction
	var key, ref *string
	err := r.db.QueryRow(ctx,
		`SELECT t.id, t.type, t.title, to_char(t.date, 'YYYY-MM-DD'), t.transaction_cost, t.external_ref,
		        t.idempotency_key, le.account_id, ABS(le.amount), t.created_at
		 FROM transactions_v2 t
		 JOIN ledger_entries le ON le.transaction_id = t.id
		 WHERE t.id = $1 AND t.user_id = $2 AND t.fundraiser_id IS NULL AND t.type IN ('income', 'expense')
		 LIMIT 1`, txID, ownerID).Scan(&m.ID, &m.Type, &m.Title, &m.Date, &m.Fee, &ref, &key, &m.AccountID, &m.Amount, &m.OccurredAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if m.Type == "expense" {
		m.Amount -= m.Fee // the ledger entry includes the fee
	}
	if ref != nil {
		m.ExternalRef = *ref
	}
	if key != nil {
		m.Key = *key
	}
	return &m, nil
}
