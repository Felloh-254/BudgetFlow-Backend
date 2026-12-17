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
	// Finish the batch even if the phone stops waiting: half a batch would be
	// sent again, and a cancelled write looks like a failed message.
	ctx = context.WithoutCancel(ctx)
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

	prefs, err := s.loadPrefs(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("load mpesa rules: %w", err)
	}
	s.processParsedItems(ctx, userID, account.ID, settings.ReviewAll, items, resp.Results, prefs)

	resp.Retried = s.settleInbox(ctx, userID, settings.ReviewAll)
	s.anchor(ctx, account.ID)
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
	prefs *ingestPrefs,
) {
	orderParsedItems(items)
	for _, item := range items {
		result := &results[item.index]
		*result = s.processWithRules(ctx, userID, accountID, item.msg, reviewAll, nil, prefs)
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
	prefs, err := s.loadPrefs(ctx, userID)
	if err != nil {
		return s.saveFailed(ctx, m, err)
	}
	return s.processWithRules(ctx, userID, mpesaAccountID, m, reviewAll, override, prefs)
}

const processAttempts = 3

// processWithRules records one message, retrying failures that are not about
// the message itself (a dropped database connection, a concurrent update).
func (s *MpesaService) processWithRules(ctx context.Context, userID, mpesaAccountID int, m *mpesa.Message, reviewAll bool, override *planOverride, prefs *ingestPrefs) models.MpesaIngestResult {
	for attempt := 1; ; attempt++ {
		res := s.processOnce(ctx, userID, mpesaAccountID, m, reviewAll, override, prefs)
		if !res.Retryable || attempt == processAttempts || ctx.Err() != nil {
			return res
		}
		time.Sleep(time.Duration(attempt) * 150 * time.Millisecond)
	}
}

// saveFailed reports a message that was understood but could not be saved.
// Status stays "unparseable" because installed app versions only keep a
// message on the phone for that status; Retryable tells newer ones to send it
// again instead of showing it as not recognised.
func (s *MpesaService) saveFailed(ctx context.Context, m *mpesa.Message, err error) models.MpesaIngestResult {
	s.log.ErrorContext(ctx, "mpesa message failed", "code", m.Code, "kind", m.Kind, "error", err)
	return models.MpesaIngestResult{
		Code: m.Code, Kind: string(m.Kind), Status: models.IngestUnparseable, Retryable: true,
		Detail: "could not save this message right now; it will be sent again",
	}
}

func (s *MpesaService) processOnce(ctx context.Context, userID, mpesaAccountID int, m *mpesa.Message, reviewAll bool, override *planOverride, prefs *ingestPrefs) models.MpesaIngestResult {
	res := models.MpesaIngestResult{Code: m.Code, Kind: string(m.Kind)}
	fail := func(err error) models.MpesaIngestResult { return s.saveFailed(ctx, m, err) }

	var rule *models.MpesaRule
	if override == nil {
		for _, k := range ruleKeys(m) {
			if r := prefs.rules[k]; r != nil {
				rule = r
				break
			}
		}
	}
	plan := planMpesa(withOwnBank(m, prefs.banks), mpesaAccountID, rule, reviewAll, override)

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
	if errors.Is(err, apperr.ErrInsufficientFunds) && plan.leavesMpesa() {
		// M-Pesa confirmed the payment, so the money was there; the app just
		// has not seen where it came from. Record it, and let the reported
		// balance settle the total.
		if err := s.accounts.RaiseBalance(ctx, mpesaAccountID, round2(plan.Posting.Amount+plan.Posting.Fee)); err != nil {
			return fail(err)
		}
		txID, err = s.post(ctx, userID, mpesaAccountID, plan)
	}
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
		return s.saveFailed(ctx, m, err)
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
	err = s.tx.Delete(ctx, id, userID)
	if errors.Is(err, apperr.ErrInsufficientFunds) {
		// Money received and since spent was taken back.
		if d, derr := s.tx.GetByID(ctx, id, userID); derr == nil {
			if rerr := s.accounts.RaiseBalance(ctx, mpesaAccountID, d.Transaction.Amount); rerr == nil {
				err = s.tx.Delete(ctx, id, userID)
			}
		}
	}
	if err != nil {
		if errors.Is(err, apperr.ErrInsufficientFunds) {
			pid, perr := s.repo.SavePending(ctx, userID, mpesaAccountID, m.Code, string(m.Kind), "waiting",
				"reversing "+m.ReversedCode+" needs more balance than the app shows", m, m.OccurredAt)
			if perr == nil {
				res.Status, res.PendingID, res.Detail = models.IngestWaiting, pid, "waiting to reverse "+m.ReversedCode
				return res
			}
		}
		return s.saveFailed(ctx, m, fmt.Errorf("reverse %s: %w", m.ReversedCode, err))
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

// settleInbox re-attempts inbox items and returns how many were recorded.
// Items leave by themselves once an earlier message arrives, a rule is saved,
// "ask me first" is turned off, or the app learns to handle them. It loops
// while progress is made, since one posting can unblock another.
func (s *MpesaService) settleInbox(ctx context.Context, userID int, reviewAll bool) int {
	posted := 0
	var prefs *ingestPrefs
	for pass := 0; pass < 5; pass++ {
		items, err := s.repo.ListPending(ctx, userID, "")
		if err != nil || len(items) == 0 {
			return posted
		}
		if prefs == nil {
			if prefs, err = s.loadPrefs(ctx, userID); err != nil {
				s.log.WarnContext(ctx, "settle inbox: load rules failed", "error", err)
				return posted
			}
		}
		progress := false
		for _, p := range items {
			var m mpesa.Message
			if err := json.Unmarshal(p.Message, &m); err != nil {
				continue
			}
			res := s.processWithRules(ctx, userID, p.AccountID, &m, reviewAll, nil, prefs)
			switch res.Status {
			case models.IngestPosted, models.IngestReversed, models.IngestDuplicate, models.IngestIgnored:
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

// ingestPrefs is what every message in a batch is judged against, loaded once
// instead of once per message.
type ingestPrefs struct {
	rules map[[2]string]*models.MpesaRule
	banks []string // words naming the banks the user has accounts with here
}

func (s *MpesaService) loadPrefs(ctx context.Context, userID int) (*ingestPrefs, error) {
	rules, err := s.loadRules(ctx, userID)
	if err != nil {
		return nil, err
	}
	accounts, err := s.accounts.ListAccountsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &ingestPrefs{rules: rules, banks: bankWords(accounts)}, nil
}

// drift returns the app balance minus the latest M-Pesa balance.
func (s *MpesaService) drift(ctx context.Context, userID, accountID int) *float64 {
	a, err := s.accounts.GetAccountByID(ctx, accountID, userID)
	if err != nil || a == nil || a.ReportedBalance == nil {
		return nil
	}
	d := round2(a.Balance + a.HeldBalance - *a.ReportedBalance)
	return &d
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
	if len(items) == 0 {
		return items, nil
	}
	prefs, err := s.loadPrefs(ctx, userID)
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
			if r := prefs.rules[k]; r != nil {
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
	// The choice may answer the same question for other items, and the saved
	// item is already part of the balance M-Pesa reported.
	if settings, err := s.repo.GetSettings(ctx, userID); err == nil {
		s.settleInbox(ctx, userID, settings.ReviewAll)
	}
	s.anchor(ctx, p.AccountID)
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
	if err := s.repo.SetSettings(ctx, userID, in); err != nil {
		return in, err
	}
	if !in.ReviewAll {
		// "Stop asking me" also covers what is already waiting.
		if _, err := s.Refresh(ctx, userID); err != nil {
			s.log.WarnContext(ctx, "settle inbox after settings change failed", "error", err)
		}
	}
	return in, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// AdjustToReported brings an account in line with the latest balance M-Pesa
// reported. The app does this by itself after every sync and import.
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
	settings, err := s.repo.GetSettings(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("load mpesa settings: %w", err)
	}
	resp := &models.MpesaIngestResponse{Results: []models.MpesaIngestResult{}}
	resp.Retried = s.settleInbox(ctx, userID, settings.ReviewAll)
	s.anchor(ctx, accountID)
	resp.Drift = s.drift(ctx, userID, accountID)
	return resp, nil
}

// Refresh settles whatever no longer needs the user: inbox items the current
// rules can record, and balances out of step with M-Pesa. The app calls it on
// opening, so improvements reach existing data without a new message.
func (s *MpesaService) Refresh(ctx context.Context, userID int) (*models.MpesaIngestResponse, error) {
	settings, err := s.repo.GetSettings(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("load mpesa settings: %w", err)
	}
	resp := &models.MpesaIngestResponse{Results: []models.MpesaIngestResult{}}
	resp.Retried = s.settleInbox(ctx, userID, settings.ReviewAll)
	lines, err := s.accounts.ListByProvider(ctx, userID, "mpesa")
	if err != nil {
		return nil, err
	}
	for _, a := range lines {
		s.anchor(ctx, a.ID)
	}
	return resp, nil
}

// anchor makes the app show the balance M-Pesa last reported.
func (s *MpesaService) anchor(ctx context.Context, accountID int) {
	moved, err := s.accounts.AnchorToReported(ctx, accountID)
	if err != nil {
		s.log.WarnContext(ctx, "match reported balance failed", "account_id", accountID, "error", err)
	} else if moved != 0 {
		s.log.InfoContext(ctx, "balance matched to m-pesa", "account_id", accountID, "moved", moved)
	}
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
