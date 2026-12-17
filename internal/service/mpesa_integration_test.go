package service

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"testing"
	"time"

	"budgetapp/internal/models"
	"budgetapp/internal/mpesa"
	"budgetapp/internal/repository"

	"github.com/jackc/pgx/v5/pgxpool"
)

// These tests need a migrated, disposable Postgres:
//
//	TEST_DATABASE_URL=postgres://... go test ./internal/service
//
// They are skipped otherwise.
type mpesaEnv struct {
	t       *testing.T
	ctx     context.Context
	db      *pgxpool.Pool
	svc     *MpesaService
	tx      *TransactionService
	acc     *repository.AccountsRepository
	user    int
	account int
}

func newMpesaEnv(t *testing.T, opening float64) *mpesaEnv {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e := &mpesaEnv{t: t, ctx: ctx, db: db, acc: repository.NewAccountsRepository(db)}
	e.tx = NewTransactionService(repository.NewTransactionRepository(db), repository.NewCategoryRepository(db), e.acc,
		repository.NewLedgerRepository(db), repository.NewAccountBalanceRepository(db), db, log)
	e.svc = NewMpesaService(e.tx, e.acc, repository.NewMpesaRepository(db), log)
	e.svc.SetImports(repository.NewMpesaImportRepository(db))
	if err := db.QueryRow(ctx, `INSERT INTO users (name, email, password_hash) VALUES ('Test', $1, 'x') RETURNING id`,
		fmt.Sprintf("t%d@example.test", time.Now().UnixNano())).Scan(&e.user); err != nil {
		t.Fatal(err)
	}
	e.account = e.newAccount(repository.NewAccount{Name: "M-Pesa", Type: "mobile_money", Provider: "mpesa", Currency: "KES", InitialBalance: opening})
	return e
}

func (e *mpesaEnv) newAccount(in repository.NewAccount) int {
	e.t.Helper()
	a, err := e.acc.CreateAccount(e.ctx, e.user, in)
	if err != nil {
		e.t.Fatal(err)
	}
	return a.ID
}

func (e *mpesaEnv) ingest(bodies ...string) *models.MpesaIngestResponse {
	e.t.Helper()
	req := models.MpesaIngestRequest{}
	for _, b := range bodies {
		req.Messages = append(req.Messages, models.IncomingSMS{Sender: "MPESA", Body: b, ReceivedAt: time.Date(2026, 7, 14, 15, 0, 20, 0, time.UTC)})
	}
	resp, err := e.svc.Ingest(e.ctx, e.user, req)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

func (e *mpesaEnv) want(balance float64, pending, transactions int) {
	e.t.Helper()
	a, err := e.acc.GetAccountByID(e.ctx, e.account, e.user)
	if err != nil {
		e.t.Fatal(err)
	}
	if math.Abs(a.Balance-balance) > 0.001 {
		e.t.Errorf("balance = %.2f, want %.2f", a.Balance, balance)
	}
	items, _ := e.svc.ListPending(e.ctx, e.user)
	if len(items) != pending {
		e.t.Errorf("inbox has %d items, want %d", len(items), pending)
	}
	var n int
	_ = e.db.QueryRow(e.ctx, `SELECT count(*) FROM transactions_v2 WHERE user_id = $1`, e.user).Scan(&n)
	if n != transactions {
		e.t.Errorf("%d transactions, want %d", n, transactions)
	}
}

const (
	smsReceived = "TKA1B2C3D4 Confirmed.You have received Ksh1,500.00 from JOHN KAMAU 0712345678 on 14/7/26 at 10:32 AM New M-PESA balance is Ksh3,250.50."
	smsSent     = "TKB2C3D4E5 Confirmed. Ksh500.00 sent to JANE WANJIKU 0722111222 on 14/7/26 at 1:05 PM. New M-PESA balance is Ksh2,743.50. Transaction cost, Ksh7.00."
	smsTill     = "TKD4E5F6G7 Confirmed. Ksh350.00 paid to MWANGI STORES. on 14/7/26 at 6:40 PM.New M-PESA balance is Ksh2,393.50. Transaction cost, Ksh0.00."
)

// The user enters today's balance, then imports messages from before it.
func TestBackfillEndsAtMpesaBalance(t *testing.T) {
	e := newMpesaEnv(t, 2393.50)
	resp := e.ingest(smsTill, smsReceived, smsSent)
	if resp.Drift == nil || *resp.Drift != 0 {
		t.Errorf("drift = %v, want 0", resp.Drift)
	}
	e.want(2393.50, 0, 3) // no invented "balance adjustment" transaction
	e.ingest(smsReceived, smsSent, smsTill)
	e.want(2393.50, 0, 3)
}

// A payment whose funding message was never seen is recorded, not parked.
func TestPaymentWithUnknownFundingPosts(t *testing.T) {
	e := newMpesaEnv(t, 0)
	e.ingest(smsSent)
	e.want(2743.50, 0, 1)
	e.ingest(smsReceived) // older message arrives late
	e.want(2743.50, 0, 2)
}

func TestTurningOffReviewClearsInbox(t *testing.T) {
	e := newMpesaEnv(t, 0)
	if _, err := e.svc.SetSettings(e.ctx, e.user, models.MpesaSettings{ReviewAll: true}); err != nil {
		t.Fatal(err)
	}
	e.ingest(smsReceived, smsSent, smsTill)
	e.want(2393.50, 3, 0) // right balance even while items wait
	if _, err := e.svc.SetSettings(e.ctx, e.user, models.MpesaSettings{}); err != nil {
		t.Fatal(err)
	}
	e.want(2393.50, 0, 3)
}

func TestManualEntryAfterReportIsKept(t *testing.T) {
	e := newMpesaEnv(t, 0)
	e.ingest(smsSent)
	if _, err := e.tx.CreateExpense(e.ctx, e.user, models.TransactionInput{Amount: 100, AccountID: e.account}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Refresh(e.ctx, e.user); err != nil {
		t.Fatal(err)
	}
	e.want(2643.50, 0, 2)
}

func TestReversalOfSpentMoney(t *testing.T) {
	e := newMpesaEnv(t, 0)
	e.ingest(smsReceived, smsSent)
	e.ingest("TKJ0K1L2M3 confirmed. Reversal of transaction TKA1B2C3D4 has been successfully reversed on 14/7/26 at 2:00 PM and Ksh1,500.00 is debited from your M-PESA account. New M-PESA account balance is Ksh0.00.")
	e.want(0, 0, 1)
}

// Both people in a payment get a message with the same code.
func TestTwoUsersShareOneCode(t *testing.T) {
	a, b := newMpesaEnv(t, 0), newMpesaEnv(t, 0)
	a.ingest(smsSent)
	b.ingest("TKB2C3D4E5 Confirmed.You have received Ksh500.00 from PETER OTIENO 0733000111 on 14/7/26 at 1:05 PM New M-PESA balance is Ksh900.00.")
	a.want(2743.50, 0, 1)
	b.want(900, 0, 1)
}

// Runs a statement through the background worker, as an upload does.
func TestStatementImport(t *testing.T) {
	e := newMpesaEnv(t, 50)
	e.newAccount(repository.NewAccount{Name: "Equity", Type: "bank", Institution: "equity", Currency: "KES"})
	t0 := time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC)
	rows := []mpesa.Message{
		{Code: "UAA1111111", Kind: mpesa.KindReceived, Amount: 1000, Counterparty: "IM BANK LIMITED", BankTransfer: true, OccurredAt: t0, Balance: f(1200)},
		{Code: "UAA2222222", Kind: mpesa.KindReceived, Amount: 300, Counterparty: "EQUITY BULK ACCOUNT", BankTransfer: true, OccurredAt: t0.Add(time.Hour), Balance: f(1500)},
		{Code: "UAA3333333", Kind: mpesa.KindReceived, Amount: 200, Counterparty: "EQUITY BULK ACCOUNT", BankTransfer: true, OccurredAt: t0.Add(2 * time.Hour), Balance: f(1700)},
		{Code: "UAA4444444", Kind: mpesa.KindSent, Amount: 1600, Fee: 13, Counterparty: "JANE", OccurredAt: t0.Add(3 * time.Hour), Balance: f(87)},
	}
	job, err := e.svc.imports.Create(e.ctx, e.user, e.account, 0, rows, len(rows))
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(e.ctx)
	defer stop()
	go e.svc.RunImportWorker(ctx)
	for i := 0; i < 100 && job.Status != models.ImportDone; i++ {
		time.Sleep(50 * time.Millisecond)
		if job, err = e.svc.GetImport(e.ctx, e.user, job.ID); err != nil {
			t.Fatal(err)
		}
	}
	if job.Status != models.ImportDone || job.Drift == nil || *job.Drift != 0 {
		t.Fatalf("job = %+v", job)
	}
	// Only the credits from the user's own bank are asked about.
	e.want(87, 2, 2)

	items, _ := e.svc.ListPending(e.ctx, e.user)
	if _, err := e.svc.Approve(e.ctx, e.user, items[0].ID, models.MpesaApproveInput{AccountMovement: "in", Remember: true}); err != nil {
		t.Fatal(err)
	}
	e.want(87, 0, 4) // one answer settles both
}

// "No, that was income" must be accepted and remembered too.
func TestBankCreditAnsweredAsIncome(t *testing.T) {
	e := newMpesaEnv(t, 0)
	e.newAccount(repository.NewAccount{Name: "Equity", Type: "bank", Institution: "equity", Currency: "KES"})
	prefs, err := e.svc.loadPrefs(e.ctx, e.user)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"UAA2222222", "UAA3333333"} {
		e.svc.processWithRules(e.ctx, e.user, e.account, &mpesa.Message{Code: code, Kind: mpesa.KindReceived, Amount: 300,
			Counterparty: "EQUITY BULK ACCOUNT", BankTransfer: true, OccurredAt: time.Now()}, false, nil, prefs)
	}
	e.want(0, 2, 0)
	items, _ := e.svc.ListPending(e.ctx, e.user)
	if _, err := e.svc.Approve(e.ctx, e.user, items[0].ID, models.MpesaApproveInput{Category: "Salary", Remember: true}); err != nil {
		t.Fatal(err)
	}
	e.want(600, 0, 2)
}
