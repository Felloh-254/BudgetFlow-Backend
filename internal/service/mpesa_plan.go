package service

import (
	"fmt"
	"math"
	"strings"
	"time"

	"budgetapp/internal/models"
	"budgetapp/internal/mpesa"
)

// Default categories for M-Pesa transactions when no rule applies.
const (
	catReceived   = "Money received"
	catDeposit    = "Cash deposit"
	catSendMoney  = "Send money"
	catBills      = "Bills"
	catShopping   = "Shopping"
	catWithdrawal = "Cash withdrawal"
	catAirtime    = "Airtime"
	catFees       = "Fees"
)

// counterAccount names the other side of a transfer before it is resolved
// to a real account id. Either ID is set (a known account), or the account
// is identified by SystemKey/Lender and created on first use.
type counterAccount struct {
	ID              int
	SystemKey       string  // "loan:fuliza", "loan:tala", "mshwari"
	Lender          string  // loan accounts
	ParentAccountID int     // internal liability account attached to this M-Pesa line
	Name            string  // display name when created
	Type            string  // "loan" or "bank"
	Opening         float64 // opening balance if the account has to be created
	// Reported is the balance the SMS reported for this account after the
	// transaction (M-Shwari balance, or minus the Fuliza outstanding amount).
	Reported *float64
	// ClearReported drops a previously reported balance that this
	// transaction makes stale without stating the new one.
	ClearReported bool
}

// mpesaPlan is how one parsed message should be handled.
type mpesaPlan struct {
	Action  string // "post", "review", "ignore", "reverse"
	Reason  string // human readable, for review/ignore
	Key     string // idempotency key
	Posting models.MpesaPosting
	// Direction for transfers: true means money flows from the counter
	// account into M-Pesa; false means from M-Pesa to the counter account.
	Inflow     bool
	Counter    *counterAccount
	MovementDirection string // in | out when only this statement's side is recorded
	OccurredAt time.Time
}

// planOverride lets a user's choice in the review inbox replace the default.
type planOverride struct {
	Title             string
	Category          string
	TransferAccountID int
	MovementDirection string
}

// ruleKeys returns the rule lookups to try for a message, most specific first.
func ruleKeys(m *mpesa.Message) [][2]string {
	name := strings.ToUpper(strings.TrimSpace(m.Counterparty))
	if name == "" {
		return nil
	}
	var keys [][2]string
	if m.Kind == mpesa.KindPaybill && m.AccountRef != "" {
		keys = append(keys, [2]string{"paybill_account", name + "|" + strings.ToUpper(strings.TrimSpace(m.AccountRef))})
	}
	return append(keys, [2]string{"counterparty", name})
}

// isOutflow reports whether money leaves M-Pesa for this kind.
func isOutflow(k mpesa.Kind) bool {
	switch k {
	case mpesa.KindSent, mpesa.KindPochi, mpesa.KindPaybill, mpesa.KindTill, mpesa.KindWithdrawal, mpesa.KindAirtime, mpesa.KindCharge:
		return true
	}
	return false
}

// planMpesa decides how a parsed message maps onto the ledger. It is pure:
// account lookups and creation happen in the service afterwards.
//
//	received/deposit                -> income
//	sent/pochi/paybill/till/
//	withdrawal/airtime              -> expense (fee as transaction cost)
//	received from a known lender    -> transfer loan -> M-Pesa (borrowing)
//	paybill to a known lender       -> transfer M-Pesa -> loan (repayment)
//	Fuliza draw / repayment         -> transfer Fuliza <-> M-Pesa
//	M-Shwari in / out               -> transfer M-Shwari <-> M-Pesa
//	reversal                        -> undo the original transaction
//
// Rules (and review-inbox overrides) can recategorise, turn a message into a
// transfer to one of the user's own accounts, force review, or ignore it.
func planMpesa(m *mpesa.Message, mpesaAccountID int, rule *models.MpesaRule, reviewAll bool, override *planOverride) mpesaPlan {
	p := mpesaPlan{Action: "post", Key: mpesa.IdempotencyKey(m.Code), OccurredAt: m.OccurredAt}
	p.Posting = models.MpesaPosting{
		Amount: round2(m.Amount),
		Date:   m.OccurredAt.Format("2006-01-02"),
		Note:   "M-Pesa " + m.Code,
	}
	name := strings.TrimSpace(m.Counterparty)

	expense := func(title, category string) {
		p.Posting.Type, p.Posting.Title, p.Posting.Category = "expense", title, category
		p.Posting.Fee = round2(m.Fee)
		p.Posting.AccountID = mpesaAccountID
	}
	income := func(title, category string) {
		p.Posting.Type, p.Posting.Title, p.Posting.Category = "income", title, category
		p.Posting.AccountID = mpesaAccountID
	}
	transfer := func(title string, inflow bool, counter *counterAccount, fee float64) {
		p.Posting.Type, p.Posting.Title = "transfer", title
		p.Posting.Fee = round2(fee)
		p.Inflow, p.Counter = inflow, counter
	}

	switch m.Kind {
	case mpesa.KindReversal:
		p.Action = "reverse"
		p.Key = mpesa.IdempotencyKey(m.ReversedCode)
		return p

	case mpesa.KindFulizaDraw:
		opening := 0.0
		var reported *float64
		if m.OtherBalance != nil {
			v := -*m.OtherBalance
			reported = &v
			opening = math.Min(0, round2(v+m.Amount+m.Fee))
		}
		p.Key = mpesa.FulizaKey(m.Code)
		transfer("Fuliza overdraft", true, &counterAccount{
			SystemKey: fmt.Sprintf("loan:fuliza:%d", mpesaAccountID), Lender: "fuliza", ParentAccountID: mpesaAccountID,
			Name: "Fuliza", Type: "loan", Opening: opening, Reported: reported,
		}, m.Fee)
		return p

	case mpesa.KindFulizaRepayment:
		counter := &counterAccount{
			SystemKey: fmt.Sprintf("loan:fuliza:%d", mpesaAccountID), Lender: "fuliza", ParentAccountID: mpesaAccountID,
			Name: "Fuliza", Type: "loan", Opening: -round2(m.Amount),
		}
		if m.OtherBalance != nil {
			v := -*m.OtherBalance // fully repaid: 0 owed
			counter.Reported = &v
		} else {
			counter.ClearReported = true // partial: new outstanding amount unknown
		}
		transfer("Fuliza repayment", false, counter, 0)
		return p

	case mpesa.KindToMshwari, mpesa.KindFromMshwari:
		in := m.Kind == mpesa.KindFromMshwari
		opening := 0.0
		if m.OtherBalance != nil {
			if in {
				opening = *m.OtherBalance + m.Amount
			} else {
				opening = math.Max(0, *m.OtherBalance-m.Amount)
			}
		} else if in {
			opening = m.Amount
		}
		title := "To M-Shwari"
		if in {
			title = "From M-Shwari"
		}
		transfer(title, in, &counterAccount{
			SystemKey: "mshwari", Name: "M-Shwari", Type: "bank", Opening: round2(opening), Reported: m.OtherBalance,
		}, m.Fee)
		return p
	}

	// Rule or override first: they win over built-in defaults.
	if override != nil && override.TransferAccountID > 0 {
		transferOwn(&p, m, name, override.TransferAccountID)
		applyOverrideText(&p, override)
		return p
	}
	if override != nil && override.MovementDirection != "" {
		p.Posting.Type, p.Posting.Title, p.Posting.AccountID = "transfer", firstNonEmpty(override.Title, "Bank transfer to M-Pesa"), mpesaAccountID
		p.MovementDirection = override.MovementDirection
		return p
	}
	if rule != nil && override == nil {
		switch rule.Action {
		case "ignore":
			return mpesaPlan{Action: "ignore", Reason: "ignored by your rule for " + name, Key: p.Key}
		case "review":
			p.Action, p.Reason = "review", "your rule asks to review "+name
		case "transfer":
			if rule.TargetAccountID != nil {
				transferOwn(&p, m, name, *rule.TargetAccountID)
				if rule.Title != "" {
					p.Posting.Title = rule.Title
				}
				return p
			}
		case "account_movement":
			if m.Kind == mpesa.KindReceived {
				p.Posting.Type, p.Posting.Title, p.Posting.AccountID = "transfer", firstNonEmpty(rule.Title, "Bank transfer to M-Pesa"), mpesaAccountID
				p.MovementDirection = "in"
				return p
			}
		}
	}

	if lender, ok := mpesa.MatchLender(name); ok && (m.Kind == mpesa.KindReceived || m.Kind == mpesa.KindPaybill) {
		counter := &counterAccount{
			SystemKey: "loan:" + lender.Key, Lender: lender.Key, Name: lender.Name + " loan", Type: "loan",
		}
		if m.Kind == mpesa.KindReceived {
			transfer("Loan from "+lender.Name, true, counter, 0)
		} else {
			counter.Opening = -round2(m.Amount) // we must have owed at least this
			transfer("Repay "+lender.Name, false, counter, m.Fee)
		}
		applyOverrideText(&p, override)
		return p
	}

	// A statement's bank label identifies the payment channel, not who owns
	// the source account. Ask once before creating a transfer from the user's
	// own bank account; the user can save that choice as a counterparty rule.
	if m.BankTransfer && m.Kind == mpesa.KindReceived {
		if rule != nil && rule.Action == "account_movement" {
			p.Posting.Type, p.Posting.Title, p.Posting.AccountID = "transfer", firstNonEmpty(rule.Title, "Bank transfer to M-Pesa"), mpesaAccountID
			p.MovementDirection = "in"
			return p
		}
		p.Action, p.Reason = "review", "confirm whether this bank-originated credit came from one of your own accounts"
		return p
	}

	switch m.Kind {
	case mpesa.KindReceived:
		income("From "+name, catReceived)
	case mpesa.KindDeposit:
		income("Cash deposit", catDeposit)
	case mpesa.KindSent:
		expense("To "+name, catSendMoney)
	case mpesa.KindPochi, mpesa.KindTill:
		expense(name, catShopping)
	case mpesa.KindPaybill:
		title := name
		if m.AccountRef != "" {
			title = fmt.Sprintf("%s (%s)", name, m.AccountRef)
		}
		expense(title, catBills)
	case mpesa.KindWithdrawal:
		expense("Cash withdrawal", catWithdrawal)
	case mpesa.KindAirtime:
		title := "Airtime"
		if strings.Contains(strings.ToLower(name), "bundle") {
			title = name // statement rows: e.g. SAFARICOM DATA BUNDLES
		}
		expense(title, catAirtime)
	case mpesa.KindCharge:
		expense("M-Pesa charges", catFees)
	default:
		return mpesaPlan{Action: "review", Reason: "unsupported message type", Key: p.Key}
	}

	if rule != nil && rule.Action == "categorize" && override == nil {
		if rule.Category != "" {
			p.Posting.Category = rule.Category
		}
		if rule.Title != "" {
			p.Posting.Title = rule.Title
		}
	}
	applyOverrideText(&p, override)

	if p.Action == "post" && reviewAll && override == nil && (rule == nil || rule.Action == "review") {
		p.Action, p.Reason = "review", "you asked to review every M-Pesa transaction"
	}
	return p
}

// transferOwn turns an income/expense message into a transfer between
// M-Pesa and one of the user's own accounts.
func transferOwn(p *mpesaPlan, m *mpesa.Message, name string, accountID int) {
	inflow := !isOutflow(m.Kind)
	title := "To " + name
	if inflow {
		title = "From " + name
	}
	p.Posting.Type, p.Posting.Title, p.Posting.Category = "transfer", title, ""
	p.Posting.AccountID = 0
	if inflow {
		p.Posting.Fee = 0
	} else {
		p.Posting.Fee = round2(m.Fee)
	}
	p.Inflow = inflow
	p.Counter = &counterAccount{ID: accountID}
}

func applyOverrideText(p *mpesaPlan, o *planOverride) {
	if o == nil {
		return
	}
	if t := strings.TrimSpace(o.Title); t != "" {
		p.Posting.Title = t
	}
	if c := strings.TrimSpace(o.Category); c != "" && p.Posting.Type != "transfer" {
		p.Posting.Category = c
	}
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
