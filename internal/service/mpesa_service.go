package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"

	"budgetapp/internal/apperr"
	"budgetapp/internal/models"
	"budgetapp/internal/mpesa"
	"budgetapp/internal/repository"
)

const (
	maxBatchMessages = 200
	maxSMSBodyLength = 1600 // ten concatenated SMS parts
)

// MpesaService turns M-Pesa SMS into ledger transactions. Raw message text
// is parsed in memory and never stored; only parsed fields of items waiting
// in the review inbox are persisted, and those are deleted once handled.
type MpesaService struct {
	tx       *TransactionService
	accounts *repository.AccountsRepository
	repo     *repository.MpesaRepository
	funds    *FundraiserService // optional: harambee SMS fallback
	imports  *repository.MpesaImportRepository
	wake     chan struct{} // nudges the statement import worker
	log      *slog.Logger
}

// SetFundraisers enables routing incoming M-Pesa money to the organizer's
// active fundraisers (SMS fallback for collections on a personal number).
func (s *MpesaService) SetFundraisers(f *FundraiserService) { s.funds = f }

func NewMpesaService(tx *TransactionService, accounts *repository.AccountsRepository, repo *repository.MpesaRepository, log *slog.Logger) *MpesaService {
	return &MpesaService{
		tx: tx, accounts: accounts, repo: repo,
		wake: make(chan struct{}, 1),
		log:  log.With("component", "service.mpesa"),
	}
}

// IsMpesaSender accepts "MPESA" and "M-PESA" in any case.
func IsMpesaSender(sender string) bool {
	var b strings.Builder
	for _, r := range sender {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToUpper(r))
		}
	}
	return b.String() == mpesa.Sender
}

type parsedItem struct {
	index   int
	msg     *mpesa.Message
	sortKey time.Time
}

// Ingest parses and records a batch of SMS. Messages are processed oldest
// first so balances build up in the order they really happened.
func (s *MpesaService) Ingest(ctx context.Context, userID int, req models.MpesaIngestRequest) (*models.MpesaIngestResponse, error) {
	if len(req.Messages) == 0 {
		return nil, apperr.Validation("messages must not be empty")
	}
	if len(req.Messages) > maxBatchMessages {
		return nil, apperr.Validation(fmt.Sprintf("send at most %d messages per batch", maxBatchMessages))
	}

	account, err := s.resolveMpesaAccount(ctx, userID, req.AccountID)
	if err != nil {
		return nil, err
	}
	settings, err := s.repo.GetSettings(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("load mpesa settings: %w", err)
	}

	resp := &models.MpesaIngestResponse{Results: make([]models.MpesaIngestResult, len(req.Messages))}
	var items []parsedItem
	for i, in := range req.Messages {
		res := &resp.Results[i]
		res.Index = i
		if !IsMpesaSender(in.Sender) {
			res.Status, res.Detail = models.IngestRejected, "only messages from MPESA are accepted"
			continue
		}
		if len(in.Body) > maxSMSBodyLength {
			res.Status, res.Detail = models.IngestUnparseable, "message too long"
			continue
		}
		receivedAt := in.ReceivedAt
		if receivedAt.IsZero() {
			receivedAt = time.Now()
		}
		m, err := mpesa.Parse(in.Body, receivedAt)
		switch {
		case errors.Is(err, mpesa.ErrNotTransaction):
			res.Status, res.Detail = models.IngestIgnored, "not a completed transaction"
			continue
		case err != nil:
			res.Status, res.Detail = models.IngestUnparseable, "format not recognised yet; keep it on the phone for review"
			continue
		}
		res.Code, res.Kind = m.Code, string(m.Kind)
		items = append(items, parsedItem{index: i, msg: m, sortKey: m.OccurredAt})
	}

	s.processParsedItems(ctx, userID, account.ID, settings.ReviewAll, items, resp.Results)

	resp.Retried = s.retryWaiting(ctx, userID, settings.ReviewAll)
	resp.Drift = s.drift(ctx, userID, account.ID)

	s.log.InfoContext(ctx, "mpesa batch ingested", "user_id", userID, "messages", len(req.Messages), "parsed", len(items), "retried", resp.Retried)
	return resp, nil
}

func (s *MpesaService) processParsedItems(
	ctx context.Context,
	userID, accountID int,
	reviewAll bool,
	items []parsedItem,
	results []models.MpesaIngestResult,
) {
	orderParsedItems(items)
	for _, item := range items {
		result := &results[item.index]
		*result = s.process(ctx, userID, accountID, item.msg, reviewAll, nil)
		result.Index = item.index
		if item.msg.Balance != nil && item.msg.Kind != mpesa.KindFulizaDraw {
			if err := s.accounts.SetReportedBalance(ctx, accountID, *item.msg.Balance, item.msg.OccurredAt, item.msg.Code); err != nil {
				s.log.WarnContext(ctx, "save reported balance failed", "error", err)
			}
		}
	}
}

// orderParsedItems sorts messages oldest first so balances build up in the
// order they really happened.
func orderParsedItems(items []parsedItem) {
	// A Fuliza draw shares its code with the payment it funded and carries no
	// time of its own, so order it just before that payment.
	byCode := map[string]time.Time{}
	for _, item := range items {
		if item.msg.Kind != mpesa.KindFulizaDraw {
			if occurredAt, ok := byCode[item.msg.Code]; !ok || item.msg.OccurredAt.Before(occurredAt) {
				byCode[item.msg.Code] = item.msg.OccurredAt
			}
		}
	}
	for i := range items {
		if items[i].msg.Kind == mpesa.KindFulizaDraw {
			if occurredAt, ok := byCode[items[i].msg.Code]; ok {
				items[i].sortKey = occurredAt.Add(-time.Nanosecond)
			}
		}
	}
	sort.SliceStable(items, func(a, b int) bool { return items[a].sortKey.Before(items[b].sortKey) })
}

// process handles one parsed message end to end.
func (s *MpesaService) process(ctx context.Context, userID, mpesaAccountID int, m *mpesa.Message, reviewAll bool, override *planOverride) models.MpesaIngestResult {
	return s.processWithRules(ctx, userID, mpesaAccountID, m, reviewAll, override, nil)
}

// processWithRules is process with an optional preloaded rule set, so bulk
// imports do not query the rules table for every row.
func (s *MpesaService) processWithRules(ctx context.Context, userID, mpesaAccountID int, m *mpesa.Message, reviewAll bool, override *planOverride, rules map[[2]string]*models.MpesaRule) models.MpesaIngestResult {
	res := models.MpesaIngestResult{Code: m.Code, Kind: string(m.Kind)}
	fail := func(err error) models.MpesaIngestResult {
		s.log.ErrorContext(ctx, "mpesa message failed", "code", m.Code, "kind", m.Kind, "error", err)
		res.Status, res.Detail = models.IngestUnparseable, "could not record this message; it will be retried"
		return res
	}

	var rule *models.MpesaRule
	if override == nil {
		for _, k := range ruleKeys(m) {
			var r *models.MpesaRule
			var err error
			if rules != nil {
				r = rules[k]
			} else if r, err = s.repo.FindRule(ctx, userID, k[0], k[1]); err != nil {
				return fail(err)
			}
			if r != nil {
				rule = r
				break
			}
		}
	}
	plan := planMpesa(m, mpesaAccountID, rule, reviewAll, override)

	if plan.Action == "reverse" {
		return s.reverse(ctx, userID, mpesaAccountID, m, plan, res)
	}

	// Already recorded through any path (SMS, PDF statement, Daraja)?
	if id, err := s.repo.TransactionIDByKey(ctx, userID, plan.Key); err != nil {
		return fail(err)
	} else if id > 0 {
		_ = s.repo.DeletePendingByCode(ctx, userID, m.Code, string(m.Kind))
		res.Status, res.TransactionID = models.IngestDuplicate, id
		return res
	}

	// Money received from a pledger (or on a line dedicated to a fundraiser)
	// belongs to the fundraiser, not to the organizer's personal income.
	if override == nil && s.funds != nil && m.Kind == mpesa.KindReceived {
		f, txID, err := s.funds.RouteIncomingSMS(ctx, userID, mpesaAccountID, m)
		if err != nil {
			return fail(err)
		}
		if f != nil {
			_ = s.repo.DeletePendingByCode(ctx, userID, m.Code, string(m.Kind))
			res.Status, res.TransactionID, res.Detail = models.IngestPosted, txID, "contribution to "+f.Title
			return res
		}
	}

	switch plan.Action {
	case "ignore":
		res.Status, res.Detail = models.IngestIgnored, plan.Reason
		return res
	case "review":
		id, err := s.repo.SavePending(ctx, userID, mpesaAccountID, m.Code, string(m.Kind), "review", plan.Reason, m, m.OccurredAt)
		if err != nil {
			return fail(err)
		}
		res.Status, res.PendingID, res.Detail = models.IngestReview, id, plan.Reason
		return res
	}

	txID, err := s.post(ctx, userID, mpesaAccountID, plan)
	if errors.Is(err, apperr.ErrInsufficientFunds) {
		id, perr := s.repo.SavePending(ctx, userID, mpesaAccountID, m.Code, string(m.Kind), "waiting",
			"not enough balance in the app yet; an earlier message is probably missing", m, m.OccurredAt)
		if perr != nil {
			return fail(perr)
		}
		res.Status, res.PendingID, res.Detail = models.IngestWaiting, id, "waiting for an earlier transaction"
		return res
	}
	var vErr *apperr.ValidationError
	if errors.As(err, &vErr) || errors.Is(err, apperr.ErrNotFound) {
		id, perr := s.repo.SavePending(ctx, userID, mpesaAccountID, m.Code, string(m.Kind), "review", errText(err), m, m.OccurredAt)
		if perr != nil {
			return fail(perr)
		}
		res.Status, res.PendingID, res.Detail = models.IngestReview, id, errText(err)
		return res
	}
	if err != nil {
		return fail(err)
	}

	_ = s.repo.DeletePendingByCode(ctx, userID, m.Code, string(m.Kind))
	res.Status, res.TransactionID = models.IngestPosted, txID
	return res
}

func errText(err error) string {
	var vErr *apperr.ValidationError
	if errors.As(err, &vErr) {
		return vErr.Message
	}
	if errors.Is(err, apperr.ErrNotFound) {
		return "the account for this transaction no longer exists"
	}
	return err.Error()
}

// post writes the planned transaction through the shared ledger path.
func (s *MpesaService) post(ctx context.Context, userID, mpesaAccountID int, plan mpesaPlan) (int, error) {
	p := plan.Posting
	if p.Amount <= 0 {
		return 0, apperr.Validation("amount must be greater than 0")
	}
	txn := models.Transaction{
		Type: p.Type, Title: p.Title, Amount: p.Amount, TrxCost: p.Fee,
		Date: p.Date, Note: p.Note, Source: "sms",
	}

	var lines []ledgerLine
	var cats []int
	switch p.Type {
	case "income":
		cat, err := s.tx.categories.FindOrCreate(ctx, userID, p.Category, "income")
		if err != nil {
			return 0, fmt.Errorf("category: %w", err)
		}
		cats = []int{cat.ID}
		txn.TrxCost = 0
		lines = []ledgerLine{{AccountID: p.AccountID, Amount: p.Amount, EntryType: "debit"}}
	case "expense":
		cat, err := s.tx.categories.FindOrCreate(ctx, userID, p.Category, "expense")
		if err != nil {
			return 0, fmt.Errorf("category: %w", err)
		}
		cats = []int{cat.ID}
		lines = []ledgerLine{{AccountID: p.AccountID, Amount: -(p.Amount + p.Fee), EntryType: "credit"}}
	case "transfer":
		if plan.MovementDirection == "in" || plan.MovementDirection == "out" {
			delta, entryType := p.Amount, "debit"
			if plan.MovementDirection == "out" {
				delta, entryType = -p.Amount, "credit"
			}
			lines = []ledgerLine{{AccountID: mpesaAccountID, Amount: delta, EntryType: entryType}}
			break
		}
		counterID, err := s.resolveCounter(ctx, userID, plan.Counter)
		if err != nil {
			return 0, err
		}
		if counterID == mpesaAccountID {
			return 0, apperr.Validation("a transfer needs two different accounts")
		}
		var extra *extraPosting
		p, extra = s.splitTransfer(ctx, userID, mpesaAccountID, counterID, plan, p)
		if extra != nil {
			// Posted first: if the main posting then fails, a retry finds
			// the same split (the counter balance is unchanged) and the
			// extra replays by its key instead of being lost.
			if err := s.postExtra(ctx, userID, txn, *extra); err != nil {
				return 0, err
			}
		}
		if p.Type == "income" {
			// The whole withdrawal was interest: no principal to move.
			return s.postExtraID(ctx, userID, txn, extraPosting{
				Key: plan.Key, Type: "income", Title: p.Title, Category: catInterest, Amount: p.Amount, AccountID: mpesaAccountID,
			})
		}
		txn.Amount, txn.TrxCost = p.Amount, p.Fee
		from, to := mpesaAccountID, counterID
		if plan.Inflow {
			from, to = counterID, mpesaAccountID
		}
		lines = []ledgerLine{
			{AccountID: from, Amount: -(p.Amount + p.Fee), EntryType: "credit"},
			{AccountID: to, Amount: p.Amount, EntryType: "debit"},
		}
	default:
		return 0, apperr.Validation("unsupported posting type " + p.Type)
	}

	for _, l := range lines {
		if err := s.tx.requireAccount(ctx, l.AccountID, userID); err != nil {
			return 0, err
		}
	}

	detail, err := s.tx.createTransactionWithLedgerEntries(ctx, userID, txn, lines, cats, plan.Key)
	if err != nil {
		return 0, err
	}
	if c := plan.Counter; c != nil && (c.Reported != nil || c.ClearReported) {
		if counterID, err := s.resolveCounter(ctx, userID, c); err == nil {
			if c.ClearReported {
				_ = s.accounts.ClearReportedBalance(ctx, counterID)
			} else {
				_ = s.accounts.SetReportedBalance(ctx, counterID, *c.Reported, plan.OccurredAt, strings.TrimPrefix(p.Note, "M-Pesa "))
			}
		}
	}
	return detail.Transaction.ID, nil
}

// extraPosting is a second transaction split off an M-Pesa transfer: the
// Fuliza fee inside a repayment, or the interest inside an investment
// withdrawal. It shares the M-Pesa code and has its own idempotency key.
type extraPosting struct {
	Key, Type, Title, Category string
	Amount                     float64
	AccountID                  int
}

// splitTransfer separates what a transfer carries beyond moving money
// between M-Pesa and a linked balance:
//
//   - Fuliza draw: the access fee is added to the debt -> "Fuliza charges".
//   - Fuliza repayment above the tracked debt: Fuliza's access and daily
//     fees, which statements never list -> "Fuliza charges".
//   - Investment withdrawal above the tracked amount invested: interest
//     earned -> income. With nothing tracked as invested, all of it is.
func (s *MpesaService) splitTransfer(ctx context.Context, userID, mpesaAccountID, counterID int, plan mpesaPlan, p models.MpesaPosting) (models.MpesaPosting, *extraPosting) {
	c := plan.Counter
	if c == nil {
		return p, nil
	}
	switch {
	case c.Lender == "fuliza" && plan.Inflow && p.Fee > 0:
		fee := p.Fee
		p.Fee = 0
		return p, &extraPosting{Key: plan.Key + ":fee", Type: "expense", Title: "Fuliza access fee", Category: catFuliza, Amount: fee, AccountID: counterID}

	case c.Lender == "fuliza" && !plan.Inflow:
		a, err := s.accounts.GetAccountByID(ctx, counterID, userID)
		if err != nil || a == nil {
			return p, nil
		}
		owed := round2(-a.Balance)
		if owed <= 0 || owed >= p.Amount {
			return p, nil // nothing tracked (can't tell), or a partial repayment
		}
		fee := round2(p.Amount - owed)
		p.Amount = owed
		return p, &extraPosting{Key: plan.Key + ":fee", Type: "expense", Title: "Fuliza charges", Category: catFuliza, Amount: fee, AccountID: mpesaAccountID}

	case c.Type == "investment" && plan.Inflow:
		a, err := s.accounts.GetAccountByID(ctx, counterID, userID)
		if err != nil || a == nil {
			return p, nil
		}
		principal := math.Max(0, round2(a.Balance))
		if principal >= p.Amount {
			return p, nil
		}
		title := "Interest from " + strings.TrimPrefix(p.Title, "Withdraw from ")
		if principal == 0 {
			p.Type, p.Title = "income", title
			return p, nil
		}
		interest := round2(p.Amount - principal)
		p.Amount = principal
		return p, &extraPosting{Key: plan.Key + ":interest", Type: "income", Title: title, Category: catInterest, Amount: interest, AccountID: mpesaAccountID}
	}
	return p, nil
}

func (s *MpesaService) postExtra(ctx context.Context, userID int, base models.Transaction, e extraPosting) error {
	_, err := s.postExtraID(ctx, userID, base, e)
	return err
}

func (s *MpesaService) postExtraID(ctx context.Context, userID int, base models.Transaction, e extraPosting) (int, error) {
	cat, err := s.tx.categories.FindOrCreate(ctx, userID, e.Category, e.Type)
	if err != nil {
		return 0, fmt.Errorf("category: %w", err)
	}
	amount, entry := e.Amount, "debit"
	if e.Type == "expense" {
		amount, entry = -e.Amount, "credit"
	}
	txn := models.Transaction{
		Type: e.Type, Title: e.Title, Amount: e.Amount, Date: base.Date, Note: base.Note, Source: base.Source,
	}
	if err := s.tx.requireAccount(ctx, e.AccountID, userID); err != nil {
		return 0, err
	}
	detail, err := s.tx.createTransactionWithLedgerEntries(ctx, userID, txn,
		[]ledgerLine{{AccountID: e.AccountID, Amount: amount, EntryType: entry}}, []int{cat.ID}, e.Key)
	if err != nil {
		return 0, err
	}
	return detail.Transaction.ID, nil
}

// resolveCounter finds (or creates, for Fuliza, M-Shwari and known lenders)
// the account on the other side of a transfer.
func (s *MpesaService) resolveCounter(ctx context.Context, userID int, c *counterAccount) (int, error) {
	if c == nil {
		return 0, apperr.Validation("transfer has no counter account")
	}
	if c.ID > 0 {
		return c.ID, nil
	}
	if c.Lender != "" && c.ParentAccountID == 0 {
		if a, err := s.accounts.FindLoanByLender(ctx, userID, c.Lender); err != nil {
			return 0, err
		} else if a != nil {
			c.ID = a.ID
			return a.ID, nil
		}
	}
	if a, err := s.accounts.FindBySystemKey(ctx, userID, c.SystemKey); err != nil {
		return 0, err
	} else if a != nil {
		c.ID = a.ID
		return a.ID, nil
	}

	institution := c.Lender
	if c.SystemKey == "mshwari" {
		institution = "mshwari"
	}
	a, err := s.accounts.CreateAccount(ctx, userID, repository.NewAccount{
		Name: c.Name, Type: c.Type, Lender: c.Lender, SystemKey: c.SystemKey, Institution: institution,
		ParentAccountID: optionalAccountID(c.ParentAccountID), InitialBalance: c.Opening, Currency: "KES",
	})
	if errors.Is(err, repository.ErrDuplicateSystemAccount) {
		a, err = s.accounts.FindBySystemKey(ctx, userID, c.SystemKey)
		if err == nil && a == nil {
			err = errors.New("system account vanished after duplicate insert")
		}
	}
	if err != nil {
		return 0, fmt.Errorf("create %s account: %w", c.Name, err)
	}
	s.log.InfoContext(ctx, "created account from m-pesa message", "user_id", userID, "account_id", a.ID, "system_key", c.SystemKey)
	c.ID = a.ID
	return a.ID, nil
}

func optionalAccountID(id int) *int {
	if id <= 0 {
		return nil
	}
	return &id
}

// reverse undoes the original transaction a reversal SMS refers to.
func (s *MpesaService) reverse(ctx context.Context, userID, mpesaAccountID int, m *mpesa.Message, plan mpesaPlan, res models.MpesaIngestResult) models.MpesaIngestResult {
	id, err := s.repo.TransactionIDByKey(ctx, userID, plan.Key)
	if err != nil {
		res.Status, res.Detail = models.IngestUnparseable, "could not look up the original transaction"
		return res
	}
	if id == 0 {
		// Not recorded (yet). Drop any pending copy so it is never posted.
		for _, k := range []mpesa.Kind{mpesa.KindSent, mpesa.KindPochi, mpesa.KindPaybill, mpesa.KindTill,
			mpesa.KindWithdrawal, mpesa.KindAirtime, mpesa.KindReceived, mpesa.KindDeposit} {
			_ = s.repo.DeletePendingByCode(ctx, userID, m.ReversedCode, string(k))
		}
		res.Status, res.Detail = models.IngestIgnored, "original transaction "+m.ReversedCode+" was not recorded"
		return res
	}
	if err := s.tx.Delete(ctx, id, userID); err != nil {
		if errors.Is(err, apperr.ErrInsufficientFunds) {
			pid, perr := s.repo.SavePending(ctx, userID, mpesaAccountID, m.Code, string(m.Kind), "waiting",
				"reversing "+m.ReversedCode+" needs more balance than the app shows", m, m.OccurredAt)
			if perr == nil {
				res.Status, res.PendingID, res.Detail = models.IngestWaiting, pid, "waiting to reverse "+m.ReversedCode
				return res
			}
		}
		s.log.ErrorContext(ctx, "reversal failed", "code", m.Code, "original", m.ReversedCode, "error", err)
		res.Status, res.Detail = models.IngestUnparseable, "could not reverse "+m.ReversedCode
		return res
	}
	// A Fuliza fee or investment interest split off the original goes too.
	for _, suffix := range []string{":fee", ":interest"} {
		if extraID, err := s.repo.TransactionIDByKey(ctx, userID, plan.Key+suffix); err == nil && extraID > 0 {
			if err := s.tx.Delete(ctx, extraID, userID); err != nil {
				s.log.WarnContext(ctx, "reverse split-off posting failed", "code", m.ReversedCode, "error", err)
			}
		}
	}
	_ = s.repo.DeletePendingByCode(ctx, userID, m.Code, string(m.Kind))
	res.Status, res.TransactionID, res.Detail = models.IngestReversed, id, "reversed "+m.ReversedCode
	return res
}

// retryWaiting re-attempts items that were waiting for an earlier message.
// It loops while progress is made, since one posting can unblock another.
func (s *MpesaService) retryWaiting(ctx context.Context, userID int, reviewAll bool) int {
	posted := 0
	for pass := 0; pass < 5; pass++ {
		waiting, err := s.repo.ListPending(ctx, userID, "waiting")
		if err != nil || len(waiting) == 0 {
			return posted
		}
		progress := false
		for _, p := range waiting {
			var m mpesa.Message
			if err := json.Unmarshal(p.Message, &m); err != nil {
				continue
			}
			res := s.process(ctx, userID, p.AccountID, &m, reviewAll, nil)
			switch res.Status {
			case models.IngestPosted, models.IngestReversed, models.IngestDuplicate:
				_, _ = s.repo.DeletePending(ctx, userID, p.ID)
				posted++
				progress = true
			}
		}
		if !progress {
			return posted
		}
	}
	return posted
}

// drift returns (app balance + effect of items still in the inbox) minus
// the latest SMS-reported balance. Inbox items are included because the SMS
// balance already reflects them; once they are saved the app catches up.
func (s *MpesaService) drift(ctx context.Context, userID, accountID int) *float64 {
	a, err := s.accounts.GetAccountByID(ctx, accountID, userID)
	if err != nil || a == nil || a.ReportedBalance == nil {
		return nil
	}
	pending, err := s.pendingNet(ctx, userID, accountID)
	if err != nil {
		return nil
	}
	d := round2(a.Balance + a.HeldBalance + pending - *a.ReportedBalance)
	return &d
}

// pendingNet sums how inbox items (review or waiting) will move the M-Pesa
// account once saved. The effect depends only on the message, not on the
// category or transfer target the user picks.
func (s *MpesaService) pendingNet(ctx context.Context, userID, accountID int) (float64, error) {
	items, err := s.repo.ListPending(ctx, userID, "")
	if err != nil {
		return 0, err
	}
	net := 0.0
	for _, p := range items {
		if p.AccountID != accountID {
			continue
		}
		var m mpesa.Message
		if json.Unmarshal(p.Message, &m) == nil {
			net += mpesaEffect(&m)
		}
	}
	return round2(net), nil
}

func (s *MpesaService) resolveMpesaAccount(ctx context.Context, userID, accountID int) (*models.Account, error) {
	if accountID > 0 {
		a, err := s.accounts.GetAccountByID(ctx, accountID, userID)
		if err != nil {
			return nil, err
		}
		if a == nil {
			return nil, apperr.ErrNotFound
		}
		if a.Type == "loan" {
			return nil, apperr.Validation("choose your M-Pesa account, not a loan account")
		}
		return a, nil
	}
	list, err := s.accounts.ListByProvider(ctx, userID, "mpesa")
	if err != nil {
		return nil, err
	}
	switch len(list) {
	case 0:
		return nil, apperr.Validation("add your M-Pesa account first (Accounts → Mobile money → M-Pesa) with its current balance")
	case 1:
		return &list[0], nil
	default:
		return nil, apperr.Validation("you have more than one M-Pesa account; send account_id to choose one")
	}
}

// ---- review inbox ----

// ListPending returns the inbox with a suggested treatment for each item.
func (s *MpesaService) ListPending(ctx context.Context, userID int) ([]models.MpesaPending, error) {
	items, err := s.repo.ListPending(ctx, userID, "")
	if err != nil {
		return nil, err
	}
	for i := range items {
		var m mpesa.Message
		if json.Unmarshal(items[i].Message, &m) != nil {
			continue
		}
		var rule *models.MpesaRule
		for _, k := range ruleKeys(&m) {
			if r, _ := s.repo.FindRule(ctx, userID, k[0], k[1]); r != nil {
				rule = r
				break
			}
		}
		plan := planMpesa(&m, items[i].AccountID, rule, false, nil)
		if plan.Action == "post" {
			sug := plan.Posting
			if plan.Counter != nil {
				if plan.Inflow {
					sug.ToAccountID, sug.FromAccountID = items[i].AccountID, plan.Counter.ID
				} else {
					sug.FromAccountID, sug.ToAccountID = items[i].AccountID, plan.Counter.ID
				}
			}
			items[i].Suggestion = &sug
		}
	}
	return items, nil
}

// Approve posts a pending item, optionally with the user's changes, and
// remembers the choice as a rule when asked.
func (s *MpesaService) Approve(ctx context.Context, userID, pendingID int, in models.MpesaApproveInput) (*models.MpesaIngestResult, error) {
	p, err := s.repo.GetPending(ctx, userID, pendingID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, apperr.ErrNotFound
	}
	var m mpesa.Message
	if err := json.Unmarshal(p.Message, &m); err != nil {
		return nil, fmt.Errorf("decode pending message: %w", err)
	}
	if in.AccountMovement != "" {
		if in.AccountMovement != "in" || !m.BankTransfer {
			return nil, apperr.Validation("account_movement is only supported as 'in' for bank-originated M-Pesa credits")
		}
	}
	if in.TransferAccountID > 0 {
		if err := s.tx.requireAccount(ctx, in.TransferAccountID, userID); err != nil {
			return nil, err
		}
	}

	if in.FundraiserID > 0 {
		if s.funds == nil {
			return nil, apperr.Validation("fundraisers are not available")
		}
		txID, err := s.funds.RecordFromMessage(ctx, userID, in.FundraiserID, &m, in.Title)
		if err != nil {
			return nil, err
		}
		_, _ = s.repo.DeletePending(ctx, userID, p.ID)
		return &models.MpesaIngestResult{Status: models.IngestPosted, Code: m.Code, Kind: string(m.Kind), TransactionID: txID, Detail: "recorded in fundraiser"}, nil
	}

	override := &planOverride{Title: in.Title, Category: in.Category, TransferAccountID: in.TransferAccountID, MovementDirection: in.AccountMovement}
	res := s.process(ctx, userID, p.AccountID, &m, false, override)
	switch res.Status {
	case models.IngestPosted, models.IngestDuplicate, models.IngestReversed:
		_, _ = s.repo.DeletePending(ctx, userID, p.ID)
	case models.IngestWaiting:
		return &res, apperr.ErrInsufficientFunds
	default:
		return &res, apperr.Validation(firstNonEmpty(res.Detail, "could not record this transaction"))
	}

	if in.Remember {
		if keys := ruleKeys(&m); len(keys) > 0 {
			rule := models.MpesaRule{MatchKind: keys[len(keys)-1][0], MatchValue: keys[len(keys)-1][1],
				Action: "categorize", Category: in.Category, Title: in.Title}
			if m.Kind == mpesa.KindPaybill && len(keys) > 1 {
				// Paybills are shared (e.g. a bank); remember per account number.
				rule.MatchKind, rule.MatchValue = keys[0][0], keys[0][1]
			}
			if in.TransferAccountID > 0 {
				id := in.TransferAccountID
				rule.Action, rule.TargetAccountID, rule.Category = "transfer", &id, ""
			} else if in.AccountMovement == "in" {
				rule.Action, rule.Category = "account_movement", ""
			}
			if _, err := s.repo.UpsertRule(ctx, userID, rule); err != nil {
				s.log.WarnContext(ctx, "save rule failed", "error", err)
			}
		}
	}
	return &res, nil
}

// Dismiss drops a pending item without recording anything.
func (s *MpesaService) Dismiss(ctx context.Context, userID, pendingID int) error {
	ok, err := s.repo.DeletePending(ctx, userID, pendingID)
	if err != nil {
		return err
	}
	if !ok {
		return apperr.ErrNotFound
	}
	return nil
}

// ---- rules & settings ----

func (s *MpesaService) ListRules(ctx context.Context, userID int) ([]models.MpesaRule, error) {
	return s.repo.ListRules(ctx, userID)
}

func (s *MpesaService) SaveRule(ctx context.Context, userID int, rl models.MpesaRule) (*models.MpesaRule, error) {
	rl.MatchValue = strings.ToUpper(strings.TrimSpace(rl.MatchValue))
	if rl.MatchKind == "" {
		rl.MatchKind = "counterparty"
	}
	if rl.Action == "" {
		rl.Action = "categorize"
	}
	switch {
	case rl.MatchValue == "":
		return nil, apperr.Validation("match_value is required")
	case rl.MatchKind != "counterparty" && rl.MatchKind != "paybill_account":
		return nil, apperr.Validation("match_kind must be counterparty or paybill_account")
	case rl.MatchKind == "paybill_account" && !strings.Contains(rl.MatchValue, "|"):
		return nil, apperr.Validation("paybill_account rules use NAME|ACCOUNT")
	}
	switch rl.Action {
	case "categorize":
		if strings.TrimSpace(rl.Category) == "" && strings.TrimSpace(rl.Title) == "" {
			return nil, apperr.Validation("a categorize rule needs a category or title")
		}
		rl.TargetAccountID = nil
	case "transfer":
		if rl.TargetAccountID == nil {
			return nil, apperr.Validation("a transfer rule needs target_account_id")
		}
		if err := s.tx.requireAccount(ctx, *rl.TargetAccountID, userID); err != nil {
			return nil, err
		}
	case "review", "ignore", "account_movement":
		rl.TargetAccountID = nil
	default:
		return nil, apperr.Validation("action must be categorize, transfer, review or ignore")
	}
	return s.repo.UpsertRule(ctx, userID, rl)
}

func (s *MpesaService) DeleteRule(ctx context.Context, userID, id int) error {
	ok, err := s.repo.DeleteRule(ctx, userID, id)
	if err != nil {
		return err
	}
	if !ok {
		return apperr.ErrNotFound
	}
	return nil
}

func (s *MpesaService) GetSettings(ctx context.Context, userID int) (models.MpesaSettings, error) {
	return s.repo.GetSettings(ctx, userID)
}

func (s *MpesaService) SetSettings(ctx context.Context, userID int, in models.MpesaSettings) (models.MpesaSettings, error) {
	return in, s.repo.SetSettings(ctx, userID, in)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// AdjustToReported brings an account's app balance in line with the latest
// SMS-reported balance by posting a one-off adjustment, then retries items
// that were waiting for funds. Waiting items are accounted for, so their
// money is not counted twice when they post afterwards.
func (s *MpesaService) AdjustToReported(ctx context.Context, userID, accountID int) (*models.MpesaIngestResponse, error) {
	a, err := s.accounts.GetAccountByID(ctx, accountID, userID)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, apperr.ErrNotFound
	}
	if a.ReportedBalance == nil {
		return nil, apperr.Validation("no SMS balance has been reported for this account yet")
	}

	pendingNet, err := s.pendingNet(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}

	diff := round2(*a.ReportedBalance - (a.Balance + a.HeldBalance + pendingNet))
	resp := &models.MpesaIngestResponse{Results: []models.MpesaIngestResult{}}
	if math.Abs(diff) >= 0.01 {
		in := models.TransactionInput{
			Title:     a.Name + " balance adjustment",
			Amount:    math.Abs(diff),
			AccountID: accountID,
			Category:  "Balance adjustment",
			Note:      "Matches the balance in your latest M-Pesa SMS",
		}
		var detail *models.TransactionDetail
		if diff > 0 {
			in.Type = "income"
			detail, err = s.tx.CreateIncome(ctx, userID, in, "")
		} else {
			in.Type = "expense"
			detail, err = s.tx.CreateExpense(ctx, userID, in, "")
		}
		if err != nil {
			return nil, err
		}
		resp.Results = append(resp.Results, models.MpesaIngestResult{Status: models.IngestPosted, TransactionID: detail.Transaction.ID, Detail: "balance adjustment"})
	}

	settings, _ := s.repo.GetSettings(ctx, userID)
	resp.Retried = s.retryWaiting(ctx, userID, settings.ReviewAll)
	resp.Drift = s.drift(ctx, userID, accountID)
	return resp, nil
}

// mpesaEffect is how a message moves the M-Pesa balance itself.
func mpesaEffect(m *mpesa.Message) float64 {
	switch m.Kind {
	case mpesa.KindReceived, mpesa.KindDeposit, mpesa.KindFromMshwari, mpesa.KindFulizaDraw:
		return m.Amount // Fuliza's access fee is added to the loan, not taken from M-Pesa
	case mpesa.KindReversal:
		return 0
	}
	return -(m.Amount + m.Fee)
}
