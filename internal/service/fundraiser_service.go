package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"budgetapp/internal/apperr"
	"budgetapp/internal/models"
	"budgetapp/internal/mpesa"
	"budgetapp/internal/repository"
)

const (
	catContributions = "Harambee contributions"
	catFundExpenses  = "Harambee expenses"
)

var (
	reMpesaCode = regexp.MustCompile(`^[A-Z0-9]{10}$`)
	reDate      = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	eat         = time.FixedZone("EAT", 3*60*60)
)

// FundraiserService runs harambee accountability. Every contribution and
// expense is posted to the fundraiser's own ledger account (owned by the
// organizer) and tagged with fundraiser_id so personal views ignore it.
type FundraiserService struct {
	repo     *repository.FundraiserRepository
	tx       *TransactionService
	accounts *repository.AccountsRepository
	users    *repository.UserRepository
	mpesa    *repository.MpesaRepository
	log      *slog.Logger
}

func NewFundraiserService(repo *repository.FundraiserRepository, tx *TransactionService, accounts *repository.AccountsRepository,
	users *repository.UserRepository, mpesaRepo *repository.MpesaRepository, log *slog.Logger) *FundraiserService {
	return &FundraiserService{repo: repo, tx: tx, accounts: accounts, users: users, mpesa: mpesaRepo,
		log: log.With("component", "service.fundraiser")}
}

// ---- access ----

// load returns the fundraiser if the user is a member. Non-members get
// ErrNotFound so fundraiser ids cannot be probed.
func (s *FundraiserService) load(ctx context.Context, userID, id int, organizerOnly bool) (*models.Fundraiser, error) {
	f, err := s.repo.GetForUser(ctx, id, userID)
	if err != nil {
		return nil, err
	}
	if f == nil {
		return nil, apperr.ErrNotFound
	}
	// A 400 with a message, not 403: the web app treats 403 as a lost session.
	if organizerOnly && f.Role != "organizer" {
		return nil, apperr.Validation("only the organizer can do this")
	}
	return f, nil
}

// ---- fundraisers ----

func (s *FundraiserService) List(ctx context.Context, userID int) ([]models.Fundraiser, error) {
	funds, err := s.repo.ListForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	for i := range funds {
		if st, err := s.stats(ctx, &funds[i]); err == nil {
			funds[i].Stats = st
		}
	}
	return funds, nil
}

func (s *FundraiserService) Get(ctx context.Context, userID, id int) (*models.FundraiserDetail, error) {
	f, err := s.load(ctx, userID, id, false)
	if err != nil {
		return nil, err
	}
	return s.detail(ctx, f)
}

func (s *FundraiserService) detail(ctx context.Context, f *models.Fundraiser) (*models.FundraiserDetail, error) {
	members, err := s.repo.ListMembers(ctx, f.ID)
	if err != nil {
		return nil, err
	}
	pledges, err := s.repo.ListPledges(ctx, f.ID)
	if err != nil {
		return nil, err
	}
	for i := range pledges {
		pledges[i].Status = pledgeStatus(pledges[i])
	}
	contribs, err := s.repo.ListContributions(ctx, f.ID)
	if err != nil {
		return nil, err
	}
	expenses, err := s.repo.ListExpenses(ctx, f.ID)
	if err != nil {
		return nil, err
	}
	bal := s.balance(ctx, f)
	f.Stats = computeStats(f, bal, pledges, contribs, expenses)
	return &models.FundraiserDetail{Fundraiser: *f, Members: members, Pledges: pledges, Contributions: contribs, Expenses: expenses}, nil
}

func (s *FundraiserService) stats(ctx context.Context, f *models.Fundraiser) (*models.FundStats, error) {
	pledges, err := s.repo.ListPledges(ctx, f.ID)
	if err != nil {
		return nil, err
	}
	contribs, err := s.repo.ListContributions(ctx, f.ID)
	if err != nil {
		return nil, err
	}
	expenses, err := s.repo.ListExpenses(ctx, f.ID)
	if err != nil {
		return nil, err
	}
	return computeStats(f, s.balance(ctx, f), pledges, contribs, expenses), nil
}

func (s *FundraiserService) balance(ctx context.Context, f *models.Fundraiser) float64 {
	a, err := s.accounts.GetAccountByID(ctx, f.AccountID, f.OwnerID)
	if err != nil || a == nil {
		return 0
	}
	return a.Balance
}

func (s *FundraiserService) Create(ctx context.Context, userID int, in models.FundraiserInput) (*models.FundraiserDetail, error) {
	f := models.Fundraiser{OwnerID: userID, Status: "active", SMSCapture: "pledgers", CollectionMethod: "personal", ShowContributorNames: true}
	if err := s.apply(ctx, userID, &f, in); err != nil {
		return nil, err
	}

	name := "Harambee: " + f.Title
	if len(name) > 60 {
		name = name[:60]
	}
	acct, err := s.accounts.CreateAccount(ctx, userID, repository.NewAccount{
		Name: name, Type: "fundraiser", InitialBalance: 0, Currency: "KES",
	})
	if err != nil {
		return nil, fmt.Errorf("create fundraiser account: %w", err)
	}
	f.AccountID = acct.ID

	var created *models.Fundraiser
	for attempt := 0; attempt < 6; attempt++ {
		f.Code = randomCode(5, codeAlphabet)
		f.PublicSlug = randomCode(16, slugAlphabet)
		created, err = s.repo.Create(ctx, f)
		if !errors.Is(err, repository.ErrDuplicateCode) {
			break
		}
	}
	if err != nil {
		_ = s.accounts.DeleteAccount(ctx, userID, acct.ID)
		return nil, fmt.Errorf("create fundraiser: %w", err)
	}
	created.Role = "organizer"
	s.log.InfoContext(ctx, "fundraiser created", "fundraiser_id", created.ID, "owner_id", userID)
	return s.detail(ctx, created)
}

func (s *FundraiserService) Update(ctx context.Context, userID, id int, in models.FundraiserInput) (*models.FundraiserDetail, error) {
	f, err := s.load(ctx, userID, id, true)
	if err != nil {
		return nil, err
	}
	if err := s.apply(ctx, f.OwnerID, f, in); err != nil {
		return nil, err
	}
	if err := s.repo.Update(ctx, *f); err != nil {
		return nil, err
	}
	return s.detail(ctx, f)
}

// apply validates input onto f. Omitted optional fields keep their values.
func (s *FundraiserService) apply(ctx context.Context, ownerID int, f *models.Fundraiser, in models.FundraiserInput) error {
	f.Title = strings.TrimSpace(in.Title)
	f.Description = strings.TrimSpace(in.Description)
	if f.Title == "" || len(f.Title) > 120 {
		return apperr.Validation("title is required (up to 120 characters)")
	}
	if len(f.Description) > 4000 {
		return apperr.Validation("description is too long")
	}
	if in.TargetAmount <= 0 {
		return apperr.Validation("target_amount must be greater than 0")
	}
	f.TargetAmount = round2(in.TargetAmount)
	if d := strings.TrimSpace(in.Deadline); d != "" {
		if !reDate.MatchString(d) {
			return apperr.Validation("deadline must be YYYY-MM-DD")
		}
		f.Deadline = &d
	} else {
		f.Deadline = nil
	}
	if in.Status != "" {
		if in.Status != "active" && in.Status != "closed" {
			return apperr.Validation("status must be active or closed")
		}
		f.Status = in.Status
	}
	if in.CollectionMethod != "" {
		switch in.CollectionMethod {
		case "paybill", "till", "pochi", "personal", "bank", "cash":
			f.CollectionMethod = in.CollectionMethod
		default:
			return apperr.Validation("collection_method must be paybill, till, pochi, personal, bank or cash")
		}
	}
	f.CollectionNumber = strings.TrimSpace(in.CollectionNumber)
	f.CollectionAccount = strings.TrimSpace(in.CollectionAccount)
	if in.SMSCapture != "" {
		switch in.SMSCapture {
		case "off", "pledgers", "all":
			f.SMSCapture = in.SMSCapture
		default:
			return apperr.Validation("sms_capture must be off, pledgers or all")
		}
	}
	if in.HeldInAccountID > 0 {
		a, err := s.accounts.GetAccountByID(ctx, in.HeldInAccountID, ownerID)
		if err != nil {
			return err
		}
		if a == nil || a.Type == "loan" || a.Type == "fundraiser" {
			return apperr.Validation("choose one of the organizer's own money accounts (e.g. M-Pesa)")
		}
		id := in.HeldInAccountID
		f.HeldInAccountID = &id
	} else if in.HeldInAccountID < 0 {
		f.HeldInAccountID = nil
	}
	if in.PublicEnabled != nil {
		f.PublicEnabled = *in.PublicEnabled
	}
	if in.ShowContributorNames != nil {
		f.ShowContributorNames = *in.ShowContributorNames
	}
	return nil
}

func (s *FundraiserService) Delete(ctx context.Context, userID, id int) error {
	f, err := s.load(ctx, userID, id, true)
	if err != nil {
		return err
	}
	has, err := s.repo.HasMoney(ctx, f.ID)
	if err != nil {
		return err
	}
	if has {
		return apperr.Validation("this fundraiser has recorded money; close it instead of deleting so the records stay")
	}
	return s.repo.Delete(ctx, f)
}

// ---- members ----

func (s *FundraiserService) AddMember(ctx context.Context, userID, id int, in models.FundMemberInput) ([]models.FundMember, error) {
	f, err := s.load(ctx, userID, id, true)
	if err != nil {
		return nil, err
	}
	if in.Role == "" {
		in.Role = "treasurer"
	}
	if in.Role != "treasurer" {
		return nil, apperr.Validation("only treasurers can be added; the organizer is the creator")
	}
	u, err := s.users.FindByEmail(ctx, strings.ToLower(strings.TrimSpace(in.Email)))
	if errors.Is(err, apperr.ErrNotFound) {
		return nil, apperr.Validation("no MyPochi user has that email; ask them to sign up first")
	}
	if err != nil {
		return nil, err
	}
	if u.ID == f.OwnerID {
		return nil, apperr.Validation("that is the organizer")
	}
	if err := s.repo.AddMember(ctx, f.ID, u.ID, in.Role); err != nil {
		return nil, err
	}
	return s.repo.ListMembers(ctx, f.ID)
}

func (s *FundraiserService) RemoveMember(ctx context.Context, userID, id, memberID int) error {
	f, err := s.load(ctx, userID, id, false)
	if err != nil {
		return err
	}
	// Organizers remove anyone; a treasurer may remove only themselves.
	if f.Role != "organizer" && memberID != userID {
		return apperr.Validation("only the organizer can remove other members")
	}
	ok, err := s.repo.RemoveMember(ctx, f.ID, memberID)
	if err != nil {
		return err
	}
	if !ok {
		return apperr.ErrNotFound
	}
	return nil
}

// ---- pledges ----

func (s *FundraiserService) pledgeFromInput(in models.PledgeInput) (models.Pledge, error) {
	p := models.Pledge{Name: strings.TrimSpace(in.Name), Note: strings.TrimSpace(in.Note), Amount: round2(in.Amount)}
	if p.Name == "" || len(p.Name) > 120 {
		return p, apperr.Validation("name is required")
	}
	if p.Amount <= 0 {
		return p, apperr.Validation("amount must be greater than 0")
	}
	if strings.TrimSpace(in.Phone) != "" {
		p.Phone = NormalizePhone(in.Phone)
		if len(p.Phone) != 12 || !strings.HasPrefix(p.Phone, "254") || strings.Contains(p.Phone, "*") {
			return p, apperr.Validation("phone must be a Kenyan mobile number, e.g. 0712 345 678")
		}
	}
	return p, nil
}

func (s *FundraiserService) AddPledge(ctx context.Context, userID, id int, in models.PledgeInput) (*models.FundraiserDetail, error) {
	f, err := s.load(ctx, userID, id, false)
	if err != nil {
		return nil, err
	}
	p, err := s.pledgeFromInput(in)
	if err != nil {
		return nil, err
	}
	var pid int
	for attempt := 0; attempt < 5; attempt++ {
		n, err := s.repo.NextPledgeNumber(ctx, f.ID)
		if err != nil {
			return nil, err
		}
		p.Ref = fmt.Sprintf("%s-%d", f.Code, n+attempt)
		pid, err = s.repo.CreatePledge(ctx, f.ID, userID, p)
		if !errors.Is(err, repository.ErrDuplicateCode) {
			if err != nil {
				return nil, err
			}
			break
		}
	}
	if pid == 0 {
		return nil, errors.New("could not allocate a pledge reference")
	}
	if err := s.rematchUnmatched(ctx, f.ID); err != nil {
		s.log.WarnContext(ctx, "rematch after pledge failed", "error", err)
	}
	return s.detail(ctx, f)
}

func (s *FundraiserService) UpdatePledge(ctx context.Context, userID, id, pledgeID int, in models.PledgeInput) (*models.FundraiserDetail, error) {
	f, err := s.load(ctx, userID, id, false)
	if err != nil {
		return nil, err
	}
	p, err := s.pledgeFromInput(in)
	if err != nil {
		return nil, err
	}
	ok, err := s.repo.UpdatePledge(ctx, f.ID, pledgeID, p)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.ErrNotFound
	}
	_ = s.rematchUnmatched(ctx, f.ID)
	return s.detail(ctx, f)
}

func (s *FundraiserService) DeletePledge(ctx context.Context, userID, id, pledgeID int) (*models.FundraiserDetail, error) {
	f, err := s.load(ctx, userID, id, false)
	if err != nil {
		return nil, err
	}
	ok, err := s.repo.DeletePledge(ctx, f.ID, pledgeID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.ErrNotFound
	}
	return s.detail(ctx, f)
}

// rematchUnmatched links unmatched contributions to pledges, e.g. after a
// pledge is added for someone who already paid.
func (s *FundraiserService) rematchUnmatched(ctx context.Context, fundID int) error {
	pledges, err := s.repo.ListPledges(ctx, fundID)
	if err != nil || len(pledges) == 0 {
		return err
	}
	contribs, err := s.repo.ListContributions(ctx, fundID)
	if err != nil {
		return err
	}
	for i := len(contribs) - 1; i >= 0; i-- { // oldest first
		c := contribs[i]
		if c.PledgeID != nil {
			continue
		}
		if p, how := matchPledge(pledges, c.AccountRef, c.Phone); p != nil {
			id := p.ID
			if _, err := s.repo.SetMatch(ctx, fundID, c.ID, &id, how); err != nil {
				return err
			}
			p.Paid += c.Amount
		}
	}
	return nil
}

// Match links (or unlinks, pledgeID 0) a contribution to a pledge by hand.
func (s *FundraiserService) Match(ctx context.Context, userID, id, contributionID int, in models.MatchInput) (*models.FundraiserDetail, error) {
	f, err := s.load(ctx, userID, id, false)
	if err != nil {
		return nil, err
	}
	var pledgeID *int
	how := ""
	if in.PledgeID > 0 {
		ok, err := s.repo.PledgeExists(ctx, f.ID, in.PledgeID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, apperr.ErrNotFound
		}
		pid := in.PledgeID
		pledgeID, how = &pid, "manual"
	}
	ok, err := s.repo.SetMatch(ctx, f.ID, contributionID, pledgeID, how)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apperr.ErrNotFound
	}
	return s.detail(ctx, f)
}

// ---- contributions ----

func normCode(code string) string { return strings.ToUpper(strings.TrimSpace(code)) }

func parseDay(d string) (time.Time, error) {
	d = strings.TrimSpace(d)
	if d == "" {
		return time.Now().In(eat), nil
	}
	t, err := time.ParseInLocation("2006-01-02", d, eat)
	if err != nil {
		return t, apperr.Validation("date must be YYYY-MM-DD")
	}
	if t.After(time.Now().In(eat).Add(24 * time.Hour)) {
		return t, apperr.Validation("date cannot be in the future")
	}
	return t.Add(12 * time.Hour), nil
}

func (s *FundraiserService) AddContribution(ctx context.Context, userID, id int, in models.ContributionInput) (*models.FundraiserDetail, error) {
	f, err := s.load(ctx, userID, id, false)
	if err != nil {
		return nil, err
	}
	c := models.Contribution{
		Amount: round2(in.Amount), ContributorName: strings.TrimSpace(in.ContributorName),
		Phone: NormalizePhone(in.Phone), Method: in.Method, MpesaCode: normCode(in.MpesaCode),
		AccountRef: strings.TrimSpace(in.AccountRef), Source: "manual",
	}
	if c.Amount <= 0 {
		return nil, apperr.Validation("amount must be greater than 0")
	}
	if c.Method == "" {
		c.Method = "cash"
		if c.MpesaCode != "" {
			c.Method = "mpesa"
		}
	}
	switch c.Method {
	case "mpesa", "cash", "bank", "other":
	default:
		return nil, apperr.Validation("method must be mpesa, cash, bank or other")
	}
	if c.MpesaCode != "" && !reMpesaCode.MatchString(c.MpesaCode) {
		return nil, apperr.Validation("M-Pesa codes are 10 letters and digits, e.g. TKA1B2C3D4")
	}
	if c.ContributedAt, err = parseDay(in.Date); err != nil {
		return nil, err
	}
	if in.PledgeID > 0 {
		ok, err := s.repo.PledgeExists(ctx, f.ID, in.PledgeID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, apperr.ErrNotFound
		}
		pid := in.PledgeID
		c.PledgeID, c.MatchType = &pid, "manual"
	}
	if _, err := s.recordContribution(ctx, f, userID, c); err != nil {
		return nil, err
	}
	return s.detail(ctx, f)
}

// ErrAlreadyPersonal means the M-Pesa code is already in the owner's
// personal books; it must be moved rather than recorded again.
var ErrAlreadyPersonal = apperr.Validation("this M-Pesa code is already recorded in your personal transactions; use “Move from my M-Pesa” instead")

// recordContribution posts the money to the fundraiser's ledger account and
// stores the contribution, auto-matching it to a pledge if possible.
// Returns the contribution's ledger transaction id.
func (s *FundraiserService) recordContribution(ctx context.Context, f *models.Fundraiser, recorderID int, c models.Contribution) (int, error) {
	key := ""
	if c.MpesaCode != "" {
		key = mpesa.IdempotencyKey(c.MpesaCode)
		if existing, err := s.repo.ContributionByCode(ctx, f.ID, c.MpesaCode); err != nil {
			return 0, err
		} else if existing > 0 {
			return 0, apperr.Validation("this M-Pesa code is already recorded for this fundraiser")
		}
		if txID, err := s.mpesa.TransactionIDByKey(ctx, f.OwnerID, key); err != nil {
			return 0, err
		} else if txID > 0 {
			return 0, ErrAlreadyPersonal
		}
	}
	if c.PledgeID == nil {
		pledges, err := s.repo.ListPledges(ctx, f.ID)
		if err != nil {
			return 0, err
		}
		if p, how := matchPledge(pledges, c.AccountRef, c.Phone); p != nil {
			id := p.ID
			c.PledgeID, c.MatchType = &id, how
		}
	}

	title := "Contribution"
	if c.ContributorName != "" {
		title = "Contribution from " + c.ContributorName
	}
	note := f.Title
	if c.MpesaCode != "" {
		note += " · M-Pesa " + c.MpesaCode
	}
	fid := f.ID
	cat, err := s.tx.categories.FindOrCreate(ctx, f.OwnerID, catContributions, "income")
	if err != nil {
		return 0, err
	}
	source := "manual" // transactions_v2.source shares the sms/daraja values
	if c.Source == "sms" || c.Source == "daraja" {
		source = c.Source
	}
	detail, err := s.tx.createTransactionWithLedgerEntries(ctx, f.OwnerID, models.Transaction{
		Type: "income", Title: title, Date: c.ContributedAt.In(eat).Format("2006-01-02"), Note: note,
		Source: source, ExternalRef: c.MpesaCode, FundraiserID: &fid,
	}, []ledgerLine{{AccountID: f.AccountID, Amount: c.Amount, EntryType: "debit"}}, []int{cat.ID}, key)
	if err != nil {
		return 0, err
	}
	c.TransactionID = detail.Transaction.ID
	if _, err := s.repo.CreateContribution(ctx, f.ID, recorderID, c); err != nil {
		// Keep the ledger and the contribution list in step.
		_ = s.tx.Delete(ctx, c.TransactionID, f.OwnerID)
		if errors.Is(err, repository.ErrDuplicateCode) {
			return 0, apperr.Validation("this M-Pesa code is already recorded for this fundraiser")
		}
		return 0, err
	}
	return c.TransactionID, nil
}

func (s *FundraiserService) DeleteContribution(ctx context.Context, userID, id, cid int) (*models.FundraiserDetail, error) {
	f, err := s.load(ctx, userID, id, false)
	if err != nil {
		return nil, err
	}
	txID, err := s.repo.ContributionTx(ctx, f.ID, cid)
	if err != nil {
		return nil, err
	}
	if txID == 0 {
		return nil, apperr.ErrNotFound
	}
	if err := s.tx.Delete(ctx, txID, f.OwnerID); err != nil {
		if errors.Is(err, apperr.ErrInsufficientFunds) {
			return nil, apperr.Validation("this money has already been spent; remove or reduce an expense first")
		}
		return nil, err
	}
	return s.detail(ctx, f)
}

// ---- expenses ----

func (s *FundraiserService) AddExpense(ctx context.Context, userID, id int, in models.FundExpenseInput) (*models.FundraiserDetail, error) {
	f, err := s.load(ctx, userID, id, false)
	if err != nil {
		return nil, err
	}
	e := models.FundExpense{
		Amount: round2(in.Amount), Fee: round2(in.Fee), Description: strings.TrimSpace(in.Description),
		PaidTo: strings.TrimSpace(in.PaidTo), ReceiptURL: strings.TrimSpace(in.ReceiptURL),
		Notes: strings.TrimSpace(in.Notes), MpesaCode: normCode(in.MpesaCode),
	}
	if e.Amount <= 0 || e.Fee < 0 {
		return nil, apperr.Validation("amount must be greater than 0 and the fee cannot be negative")
	}
	if e.Description == "" {
		return nil, apperr.Validation("say what the money was spent on")
	}
	if e.ReceiptURL != "" && !strings.HasPrefix(e.ReceiptURL, "https://") && !strings.HasPrefix(e.ReceiptURL, "http://") {
		return nil, apperr.Validation("receipt link must start with https://")
	}
	if e.MpesaCode != "" && !reMpesaCode.MatchString(e.MpesaCode) {
		return nil, apperr.Validation("M-Pesa codes are 10 letters and digits, e.g. TKA1B2C3D4")
	}
	day, err := parseDay(in.SpentOn)
	if err != nil {
		return nil, err
	}
	e.SpentOn = day.Format("2006-01-02")
	if _, err := s.recordExpense(ctx, f, userID, e); err != nil {
		return nil, err
	}
	return s.detail(ctx, f)
}

func (s *FundraiserService) recordExpense(ctx context.Context, f *models.Fundraiser, recorderID int, e models.FundExpense) (int, error) {
	key := ""
	if e.MpesaCode != "" {
		key = mpesa.IdempotencyKey(e.MpesaCode)
		if txID, err := s.mpesa.TransactionIDByKey(ctx, f.OwnerID, key); err != nil {
			return 0, err
		} else if txID > 0 {
			return 0, apperr.Validation("this M-Pesa code is already recorded; use “Move from my M-Pesa” if it is in your personal transactions")
		}
	}
	cat, err := s.tx.categories.FindOrCreate(ctx, f.OwnerID, catFundExpenses, "expense")
	if err != nil {
		return 0, err
	}
	fid := f.ID
	note := f.Title
	if e.PaidTo != "" {
		note += " · paid to " + e.PaidTo
	}
	detail, err := s.tx.createTransactionWithLedgerEntries(ctx, f.OwnerID, models.Transaction{
		Type: "expense", Title: e.Description, Amount: e.Amount, TrxCost: e.Fee, Date: e.SpentOn, Note: note,
		Source: "manual", ExternalRef: e.MpesaCode, FundraiserID: &fid,
	}, []ledgerLine{{AccountID: f.AccountID, Amount: -(e.Amount + e.Fee), EntryType: "credit"}}, []int{cat.ID}, key)
	if errors.Is(err, apperr.ErrInsufficientFunds) {
		return 0, apperr.Validation("the fundraiser doesn't have that much recorded yet; record the contributions first")
	}
	if err != nil {
		return 0, err
	}
	e.TransactionID = detail.Transaction.ID
	if _, err := s.repo.CreateExpense(ctx, f.ID, recorderID, e); err != nil {
		_ = s.tx.Delete(ctx, e.TransactionID, f.OwnerID)
		return 0, err
	}
	return e.TransactionID, nil
}

func (s *FundraiserService) DeleteExpense(ctx context.Context, userID, id, eid int) (*models.FundraiserDetail, error) {
	f, err := s.load(ctx, userID, id, false)
	if err != nil {
		return nil, err
	}
	txID, err := s.repo.ExpenseTx(ctx, f.ID, eid)
	if err != nil {
		return nil, err
	}
	if txID == 0 {
		return nil, apperr.ErrNotFound
	}
	if err := s.tx.Delete(ctx, txID, f.OwnerID); err != nil {
		return nil, err
	}
	return s.detail(ctx, f)
}

// ---- moving personal transactions into a fundraiser ----

// MoveTransaction reassigns one of the organizer's personal income or
// expense transactions (typically an M-Pesa SMS saved before the app knew it
// was for the fundraiser) into the fundraiser's books.
func (s *FundraiserService) MoveTransaction(ctx context.Context, userID, id int, in models.FromTransactionInput) (*models.FundraiserDetail, error) {
	f, err := s.load(ctx, userID, id, true)
	if err != nil {
		return nil, err
	}
	m, err := s.repo.GetMovable(ctx, f.OwnerID, in.TransactionID)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, apperr.ErrNotFound
	}
	day, _ := time.ParseInLocation("2006-01-02", m.Date, eat)
	day = day.Add(12 * time.Hour)

	// Remove it from the personal books first (this reverses its ledger
	// effect), then record it against the fundraiser with the same key.
	if err := s.tx.Delete(ctx, m.ID, f.OwnerID); err != nil {
		if errors.Is(err, apperr.ErrInsufficientFunds) {
			return nil, apperr.Validation("moving this would take the account below zero")
		}
		return nil, err
	}
	restore := func() {
		// Best effort: put the personal transaction back if recording fails.
		in := models.TransactionInput{Title: m.Title, Amount: m.Amount, AccountID: m.AccountID, Date: m.Date}
		if m.Type == "income" {
			in.Type = "income"
			_, _ = s.tx.CreateIncome(ctx, f.OwnerID, in, m.Key)
		} else {
			in.Type, in.TrxCost = "expense", m.Fee
			_, _ = s.tx.CreateExpense(ctx, f.OwnerID, in, m.Key)
		}
	}

	if f.HeldInAccountID == nil {
		// The money is physically in that account now.
		acc := m.AccountID
		f.HeldInAccountID = &acc
		_ = s.repo.Update(ctx, *f)
	}

	if m.Type == "income" {
		name := strings.TrimSpace(strings.TrimPrefix(m.Title, "From "))
		_, err = s.recordContribution(ctx, f, userID, models.Contribution{
			Amount: round2(m.Amount), ContributorName: name, Method: "mpesa", MpesaCode: m.ExternalRef,
			Source: "sms", ContributedAt: day,
		})
	} else {
		_, err = s.recordExpense(ctx, f, userID, models.FundExpense{
			Amount: round2(m.Amount), Fee: round2(m.Fee), Description: m.Title, SpentOn: m.Date, MpesaCode: m.ExternalRef,
		})
	}
	if err != nil {
		restore()
		return nil, err
	}
	return s.detail(ctx, f)
}

// ---- SMS fallback ----

// RouteIncomingSMS decides whether money received on the organizer's own
// M-Pesa belongs to one of their active fundraisers, and records it there.
// It returns the fundraiser and transaction id when it handled the message.
func (s *FundraiserService) RouteIncomingSMS(ctx context.Context, ownerID, accountID int, m *mpesa.Message) (*models.Fundraiser, int, error) {
	if m.Kind != mpesa.KindReceived {
		return nil, 0, nil
	}
	funds, err := s.repo.ActiveHeldIn(ctx, ownerID, accountID)
	if err != nil || len(funds) == 0 {
		return nil, 0, err
	}
	var target *models.Fundraiser
	for i := range funds {
		pledges, err := s.repo.ListPledges(ctx, funds[i].ID)
		if err != nil {
			return nil, 0, err
		}
		if p, _ := matchPledge(pledges, "", m.CounterpartyPhone); p != nil {
			target = &funds[i]
			break
		}
	}
	if target == nil {
		var all []*models.Fundraiser
		for i := range funds {
			if funds[i].SMSCapture == "all" {
				all = append(all, &funds[i])
			}
		}
		if len(all) == 1 {
			target = all[0]
		}
	}
	if target == nil {
		return nil, 0, nil
	}
	txID, err := s.recordContribution(ctx, target, ownerID, models.Contribution{
		Amount: round2(m.Amount), ContributorName: m.Counterparty, Phone: m.CounterpartyPhone, Method: "mpesa",
		MpesaCode: m.Code, Source: "sms", ContributedAt: m.OccurredAt,
	})
	if err != nil {
		return nil, 0, err
	}
	return target, txID, nil
}

// RecordFromMessage records a parsed M-Pesa message against a fundraiser by
// the user's explicit choice (review inbox): money in becomes a contribution,
// money out an expense.
func (s *FundraiserService) RecordFromMessage(ctx context.Context, userID, id int, m *mpesa.Message, title string) (int, error) {
	f, err := s.load(ctx, userID, id, false)
	if err != nil {
		return 0, err
	}
	if f.OwnerID != userID {
		return 0, apperr.Validation("only the organizer's own M-Pesa can be recorded into this fundraiser")
	}
	if !isOutflow(m.Kind) {
		return s.recordContribution(ctx, f, userID, models.Contribution{
			Amount: round2(m.Amount), ContributorName: m.Counterparty, Phone: m.CounterpartyPhone, Method: "mpesa",
			MpesaCode: m.Code, Source: "sms", ContributedAt: m.OccurredAt,
		})
	}
	desc := strings.TrimSpace(title)
	if desc == "" {
		desc = "Payment to " + m.Counterparty
	}
	return s.recordExpense(ctx, f, userID, models.FundExpense{
		Amount: round2(m.Amount), Fee: round2(m.Fee), Description: desc, PaidTo: m.Counterparty,
		SpentOn: m.OccurredAt.In(eat).Format("2006-01-02"), MpesaCode: m.Code,
	})
}
