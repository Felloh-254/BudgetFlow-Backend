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
	catFuliza     = "Fuliza charges"
	catInterest   = "Interest"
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
	Inflow            bool
	Counter           *counterAccount
	MovementDirection string // in | out when only this statement's side is recorded
	OccurredAt        time.Time
}

// leavesMpesa reports whether the plan takes money out of the M-Pesa line.
func (p mpesaPlan) leavesMpesa() bool {
	if p.Posting.Type == "transfer" {
		return p.MovementDirection == "out" || (p.MovementDirection == "" && !p.Inflow)
	}
	return p.Posting.Type == "expense"
}

// bankWords returns the words that identify the user's own bank accounts in
// M-Pesa counterparty names ("EQUITY BULK ACCOUNT", "KCB BANK").
func bankWords(accounts []models.Account) []string {
	generic := map[string]bool{"BANK": true, "ACCOUNT": true, "SAVINGS": true, "CURRENT": true, "OTHER": true, "MY": true, "THE": true}
	names := map[string][]string{"coop": {"CO-OP", "COOP", "CO-OPERATIVE", "COOPERATIVE"}, "im": {"I&M", "IM BANK"}, "dtb": {"DTB", "DIAMOND TRUST"}, "family": {"FAMILY BANK"}}
	var out []string
	for _, a := range accounts {
		if a.Type != "bank" {
			continue
		}
		if known, ok := names[a.Institution]; ok {
			out = append(out, known...)
			continue
		}
		word := strings.ToUpper(a.Institution)
		if word == "" || strings.HasPrefix(word, "OTHER") {
			word = ""
			for _, w := range strings.Fields(strings.ToUpper(a.Name)) {
				if len(w) >= 3 && !generic[w] {
					word = w
					break
				}
			}
		}
		if word != "" {
			out = append(out, word)
		}
	}
	return out
}

// withOwnBank keeps the "was this your own money?" question only for credits
// from a bank the user tracks here, where counting them as income would
// double it. Anyone else's bank transfer is simply money received.
func withOwnBank(m *mpesa.Message, banks []string) *mpesa.Message {
	if !m.BankTransfer {
		return m
	}
	name := " " + strings.ToUpper(m.Counterparty) + " "
	for _, b := range banks {
		if strings.Contains(name, " "+b+" ") {
			return m
		}
	}
	c := *m
	c.BankTransfer = false
	return &c
}

// merchantCategories gives well-known payees a more useful category than the
// payment method does. Matched on whole words; saved rules always win.
var merchantCategories = []struct {
	category string
	words    []string
}{
	{"Food", []string{"NAIVAS", "QUICKMART", "QUICK MART", "CARREFOUR", "CHANDARANA", "CLEANSHELF", "MAGUNAS", "EASTMATT", "SUPERMARKET", "SUPERMARKETS", "MINIMART", "GROCERY", "GROCERIES", "BUTCHERY", "BAKERY", "RESTAURANT", "CAFE", "HOTEL", "EATERY", "KFC", "JAVA", "GALITOS", "PIZZA INN", "CHICKEN INN", "GLOVO"}},
	{"Transport", []string{"UBER", "BOLT", "LITTLE CAB", "TOTALENERGIES", "RUBIS", "SHELL", "PETROL", "SERVICE STATION", "MATATU", "MOVERS", "SHUTTLE", "KENYA RAILWAYS", "NTSA", "PARKING"}},
	{"Bills", []string{"KPLC", "KENYA POWER", "NAIROBI WATER", "WATER", "ZUKU", "SAFARICOM HOME", "FAIBA", "DSTV", "GOTV", "STARTIMES", "MULTICHOICE", "TOKEN", "TOKENS"}},
	{"Rent", []string{"APARTMENTS", "APARTMENT", "REALTORS", "LANDLORD", "RENT"}},
	{"Health", []string{"PHARMACY", "CHEMIST", "HOSPITAL", "CLINIC", "MEDICAL", "DENTAL", "SHA", "SHIF", "NHIF", "GOODLIFE"}},
	{"Education", []string{"SCHOOL", "ACADEMY", "UNIVERSITY", "COLLEGE", "HELB"}},
	{"Entertainment", []string{"NETFLIX", "SPOTIFY", "SHOWMAX", "CINEMA"}},
	{"Airtime", []string{"AIRTIME", "DATA BUNDLES"}},
}

func categoryFor(name, fallback string) string {
	n := " " + strings.Join(strings.FieldsFunc(strings.ToUpper(name), func(r rune) bool {
		return strings.ContainsRune(" .,()-/&'", r)
	}), " ") + " "
	for _, c := range merchantCategories {
		for _, w := range c.words {
			if strings.Contains(n, " "+w+" ") {
				return c.category
			}
		}
	}
	return fallback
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
		inv, _ := mpesa.MatchInvestment("M-Shwari")
		counter := investmentCounter(mpesaAccountID, inv)
		if in {
			// Withdrawing more than we know was saved: the rest was there
			// before tracking started, plus interest the SMS balance shows.
			counter.Opening = round2(m.Amount)
			if m.OtherBalance != nil {
				counter.Opening = round2(*m.OtherBalance + m.Amount)
			}
		}
		counter.Reported = m.OtherBalance
		investmentTransfer(&p, m, inv, in, counter)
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

	if inv, ok := matchInvestment(m, name); ok {
		in := !isOutflow(m.Kind)
		counter := investmentCounter(mpesaAccountID, inv)
		if in {
			counter.Opening = round2(m.Amount) // invested before tracking started
		}
		investmentTransfer(&p, m, inv, in, counter)
		applyOverrideText(&p, override)
		return p
	}

	// A statement's bank label identifies the payment channel, not who owns
	// the source account. Ask once before creating a transfer from the user's
	// own bank account; the user can save that choice as a counterparty rule.
	// An answer (now, or remembered as a rule) settles it.
	if m.BankTransfer && m.Kind == mpesa.KindReceived && override == nil && (rule == nil || rule.Action == "review") {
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
		expense(name, categoryFor(name, catShopping))
	case mpesa.KindPaybill:
		title := name
		if m.AccountRef != "" {
			title = fmt.Sprintf("%s (%s)", name, m.AccountRef)
		}
		expense(title, categoryFor(name, catBills))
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

// matchInvestment reports money moved to or from a savings/investment
// product. Shop payments (Pochi, till) never count, even when the shop's
// name happens to contain an investment word.
func matchInvestment(m *mpesa.Message, name string) (mpesa.Investment, bool) {
	switch m.Kind {
	case mpesa.KindSent, mpesa.KindPaybill, mpesa.KindReceived:
		return mpesa.MatchInvestment(name)
	}
	return mpesa.Investment{}, false
}

// investmentCounter is the investment tracked inside an M-Pesa line, the
// same way Fuliza is: it is shown on the M-Pesa card, not as an account.
func investmentCounter(mpesaAccountID int, inv mpesa.Investment) *counterAccount {
	return &counterAccount{
		SystemKey:       fmt.Sprintf("invest:%s:%d", inv.Key, mpesaAccountID),
		ParentAccountID: mpesaAccountID,
		Name:            inv.Name,
		Type:            "investment",
	}
}

// investmentTransfer records money invested (out of M-Pesa) or withdrawn
// (back into M-Pesa). On withdrawal, anything above the tracked amount is
// booked as interest when the transaction is posted.
func investmentTransfer(p *mpesaPlan, m *mpesa.Message, inv mpesa.Investment, in bool, counter *counterAccount) {
	p.Posting.Type, p.Posting.Category, p.Posting.AccountID = "transfer", "", 0
	p.Posting.Title = "Invest in " + inv.Name
	p.Posting.Fee = round2(m.Fee)
	if in {
		p.Posting.Title, p.Posting.Fee = "Withdraw from "+inv.Name, 0
	}
	p.Inflow, p.Counter = in, counter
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
