// Package mpesa parses Safaricom M-Pesa confirmation SMS and statement PDF
// rows into structured transactions. The parsing logic is independently
// testable and shared by SMS sync, statement imports and fundraiser fallback.
//
// Safaricom changes wording from time to time, so every pattern is
// deliberately tolerant of missing spaces, optional punctuation and case.
// Anything with a transaction code that no pattern recognises is reported as
// ErrUnrecognized so the caller can keep it for manual review.
package mpesa

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Sender is the SMS sender id Safaricom uses for M-Pesa notifications.
const Sender = "MPESA"

// Kind identifies what an M-Pesa message describes.
type Kind string

const (
	KindReceived        Kind = "received"         // money from a person, business or lender
	KindSent            Kind = "sent"             // send money to a phone number
	KindPochi           Kind = "pochi"            // send to Pochi la Biashara (name only, no number)
	KindPaybill         Kind = "paybill"          // pay bill, has an account number
	KindTill            Kind = "till"             // buy goods (till)
	KindWithdrawal      Kind = "withdrawal"       // cash out at an agent
	KindDeposit         Kind = "deposit"          // cash in at an agent
	KindAirtime         Kind = "airtime"          // airtime purchase
	KindFulizaDraw      Kind = "fuliza_draw"      // Fuliza overdraft used
	KindFulizaRepayment Kind = "fuliza_repayment" // M-Pesa balance used to repay Fuliza
	KindToMshwari       Kind = "to_mshwari"       // M-Pesa -> M-Shwari savings
	KindFromMshwari     Kind = "from_mshwari"     // M-Shwari savings -> M-Pesa
	KindReversal        Kind = "reversal"         // an earlier transaction was reversed
	KindCharge          Kind = "charge"           // statement fee row with no payment to attach to
)

var (
	// ErrNotTransaction means the text is not a completed transaction
	// (promotions, failed attempts, balance queries). Safe to discard.
	ErrNotTransaction = errors.New("not an m-pesa transaction confirmation")
	// ErrUnrecognized means it looks like a transaction but no pattern
	// matched. The caller should keep it for manual review.
	ErrUnrecognized = errors.New("unrecognized m-pesa transaction format")
)

// Message is a parsed M-Pesa confirmation. Amounts are in KES.
type Message struct {
	Code              string    `json:"code"`
	Kind              Kind      `json:"kind"`
	Amount            float64   `json:"amount"`
	Fee               float64   `json:"fee"` // transaction cost, or Fuliza access fee
	Counterparty      string    `json:"counterparty,omitempty"`
	CounterpartyPhone string    `json:"counterparty_phone,omitempty"` // phone, shortcode or agent number as shown
	AccountRef        string    `json:"account_ref,omitempty"`        // Paybill account number
	OccurredAt        time.Time `json:"occurred_at"`
	Balance           *float64  `json:"balance,omitempty"`       // M-Pesa balance after the transaction
	OtherBalance      *float64  `json:"other_balance,omitempty"` // M-Shwari balance, or Fuliza outstanding
	ReversedCode      string    `json:"reversed_code,omitempty"` // for KindReversal
	BankTransfer      bool      `json:"bank_transfer,omitempty"` // statement row explicitly identifies a bank-originated wallet credit
}

// eat is Kenya time. A fixed zone avoids depending on tzdata on the host.
var eat = time.FixedZone("EAT", 3*60*60)

const amt = `Ksh\.?\s?([\d,]+(?:\.\d{1,2})?)`
const when = `on\s*(\d{1,2}/\d{1,2}/\d{2,4})\s*at\s*(\d{1,2}:\d{2}\s*[AP]M)`

var (
	reCode    = regexp.MustCompile(`^\s*([A-Z0-9]{10})\b`)
	reConfirm = regexp.MustCompile(`(?i)\bconfirmed\b`)
	reWhen    = regexp.MustCompile(`(?i)` + when)
	reBalance = regexp.MustCompile(`(?i)M-?PESA\s+balance\s+is\s*` + amt)
	reFee     = regexp.MustCompile(`(?i)Transaction\s+cost,?\s*` + amt)

	reReversal = regexp.MustCompile(`(?i)Transaction\s+([A-Z0-9]{10})\s+has\s+been\s+reversed`)

	reFulizaDraw        = regexp.MustCompile(`(?i)Fuliza\s+M-?PESA\s+amount\s+is\s*` + amt)
	reFulizaAccessFee   = regexp.MustCompile(`(?i)Access\s+Fee\s+charged\s*` + amt)
	reFulizaOutstanding = regexp.MustCompile(`(?i)outstanding\s+amount\s+is\s*` + amt)
	reFulizaRepay       = regexp.MustCompile(`(?i)` + amt + `\s+from\s+your\s+M-?PESA\s+has\s+been\s+used\s+to\s+(fully|partially)\s+pay\s+your\s+outstanding\s+Fuliza`)

	reToMshwari      = regexp.MustCompile(`(?i)` + amt + `\s+transferred\s+to\s+M-?Shwari\s+account`)
	reFromMshwari    = regexp.MustCompile(`(?i)` + amt + `\s+transferred\s+from\s+M-?Shwari\s+account`)
	reMshwariBalance = regexp.MustCompile(`(?i)M-?Shwari\s+(?:saving\s+account\s+)?balance\s+is\s*` + amt)

	reReceived   = regexp.MustCompile(`(?i)received\s*` + amt + `\s+from\s+(.+?)\s*` + when)
	reAirtime    = regexp.MustCompile(`(?i)bought\s*` + amt + `\s+of\s+airtime(?:\s+for\s+(\+?\d+))?\s*` + when)
	rePaybill    = regexp.MustCompile(`(?i)` + amt + `\s+sent\s+to\s+(.+?)\s+for\s+account\s+(.+?)\s*` + when)
	reTill       = regexp.MustCompile(`(?i)` + amt + `\s+paid\s+to\s+(.+?)\.?\s*` + when)
	reSent       = regexp.MustCompile(`(?i)` + amt + `\s+sent\s+to\s+(.+?)\s*` + when)
	reWithdrawal = regexp.MustCompile(`(?i)Withdraw\s*` + amt + `\s+from\s+(.+?)\s*New\s+M-?PESA`)
	reDeposit    = regexp.MustCompile(`(?i)Give\s*` + amt + `\s+cash\s+to\s+(.+?)\s*New\s+M-?PESA`)

	// Trailing phone (07.., 2547.., +2547.., masked 0712***678) or shortcode.
	reTrailingNumber = regexp.MustCompile(`^(.*?)\s+(\+?\d[\d*]{4,13}\d)$`)
	// Agent prefix "123456 - JOYLAND AGENCIES".
	reAgentPrefix = regexp.MustCompile(`^(\d{4,8})\s*-\s*(.+)$`)
	reSpaces      = regexp.MustCompile(`\s+`)
)

// Parse parses one SMS body. receivedAt is the phone's receive time and is
// used when the message itself carries no date (Fuliza notices do not).
func Parse(body string, receivedAt time.Time) (*Message, error) {
	text := strings.TrimSpace(reSpaces.ReplaceAllString(body, " "))

	codeMatch := reCode.FindStringSubmatch(text)
	if codeMatch == nil || !reConfirm.MatchString(text) {
		return nil, ErrNotTransaction
	}
	m := &Message{Code: codeMatch[1]}

	m.OccurredAt = receivedAt.In(eat)
	if w := reWhen.FindStringSubmatch(text); w != nil {
		if t, ok := parseWhen(w[1], w[2]); ok {
			m.OccurredAt = t
		}
	}
	if b := reBalance.FindStringSubmatch(text); b != nil {
		v := money(b[1])
		m.Balance = &v
	}
	if f := reFee.FindStringSubmatch(text); f != nil {
		m.Fee = money(f[1])
	}

	switch {
	case match(reReversal, text) != nil:
		m.Kind = KindReversal
		m.ReversedCode = match(reReversal, text)[1]

	case match(reFulizaDraw, text) != nil:
		m.Kind = KindFulizaDraw
		m.Amount = money(match(reFulizaDraw, text)[1])
		m.Fee = 0
		if f := match(reFulizaAccessFee, text); f != nil {
			m.Fee = money(f[1])
		}
		if o := match(reFulizaOutstanding, text); o != nil {
			v := money(o[1])
			m.OtherBalance = &v
		}
		m.Counterparty = "Fuliza M-PESA"

	case match(reFulizaRepay, text) != nil:
		r := match(reFulizaRepay, text)
		m.Kind = KindFulizaRepayment
		m.Amount = money(r[1])
		m.Counterparty = "Fuliza M-PESA"
		if strings.EqualFold(r[2], "fully") {
			zero := 0.0
			m.OtherBalance = &zero // nothing outstanding any more
		}

	case match(reToMshwari, text) != nil:
		m.Kind = KindToMshwari
		m.Amount = money(match(reToMshwari, text)[1])
		m.Counterparty = "M-Shwari"
		m.OtherBalance = mshwariBalance(text)

	case match(reFromMshwari, text) != nil:
		m.Kind = KindFromMshwari
		m.Amount = money(match(reFromMshwari, text)[1])
		m.Counterparty = "M-Shwari"
		m.OtherBalance = mshwariBalance(text)

	case match(reReceived, text) != nil:
		r := match(reReceived, text)
		m.Kind = KindReceived
		m.Amount = money(r[1])
		m.Counterparty, m.CounterpartyPhone = splitNumber(r[2])

	case match(reAirtime, text) != nil:
		r := match(reAirtime, text)
		m.Kind = KindAirtime
		m.Amount = money(r[1])
		m.Counterparty = "Safaricom Airtime"
		m.CounterpartyPhone = r[2]

	case match(rePaybill, text) != nil:
		r := match(rePaybill, text)
		m.Kind = KindPaybill
		m.Amount = money(r[1])
		m.Counterparty = cleanName(r[2])
		m.AccountRef = strings.TrimSpace(r[3])

	case match(reTill, text) != nil:
		r := match(reTill, text)
		m.Kind = KindTill
		m.Amount = money(r[1])
		m.Counterparty = cleanName(r[2])

	case match(reSent, text) != nil:
		r := match(reSent, text)
		m.Amount = money(r[1])
		m.Counterparty, m.CounterpartyPhone = splitNumber(r[2])
		if m.CounterpartyPhone == "" {
			// Pochi la Biashara confirmations show the business name only.
			m.Kind = KindPochi
		} else {
			m.Kind = KindSent
		}

	case match(reWithdrawal, text) != nil:
		r := match(reWithdrawal, text)
		m.Kind = KindWithdrawal
		m.Amount = money(r[1])
		m.Counterparty, m.CounterpartyPhone = splitAgent(r[2])

	case match(reDeposit, text) != nil:
		r := match(reDeposit, text)
		m.Kind = KindDeposit
		m.Amount = money(r[1])
		m.Counterparty, m.CounterpartyPhone = splitAgent(r[2])

	default:
		return nil, ErrUnrecognized
	}

	if m.Kind != KindReversal && m.Amount <= 0 {
		return nil, ErrUnrecognized
	}
	return m, nil
}

func match(re *regexp.Regexp, s string) []string { return re.FindStringSubmatch(s) }

func money(s string) float64 {
	v, _ := strconv.ParseFloat(strings.ReplaceAll(s, ",", ""), 64)
	return v
}

func mshwariBalance(text string) *float64 {
	if b := reMshwariBalance.FindStringSubmatch(text); b != nil {
		v := money(b[1])
		return &v
	}
	return nil
}

// parseWhen parses "14/7/26" + "10:32 AM" in Kenya time.
func parseWhen(date, clock string) (time.Time, bool) {
	clock = strings.ToUpper(strings.ReplaceAll(clock, " ", ""))
	for _, layout := range []string{"2/1/06 3:04PM", "2/1/2006 3:04PM"} {
		if t, err := time.ParseInLocation(layout, date+" "+clock, eat); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func cleanName(s string) string {
	return strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), "."))
}

func splitNumber(s string) (name, number string) {
	s = cleanName(s)
	if m := reTrailingNumber.FindStringSubmatch(s); m != nil {
		return strings.TrimSpace(m[1]), m[2]
	}
	return s, ""
}

func splitAgent(s string) (name, number string) {
	s = cleanName(s)
	if m := reAgentPrefix.FindStringSubmatch(s); m != nil {
		return strings.TrimSpace(m[2]), m[1]
	}
	return s, ""
}

// IdempotencyKey is the key every capture path (SMS, PDF statement, Daraja) uses for
// an M-Pesa transaction code, so it is never recorded twice.
func IdempotencyKey(code string) string {
	return "mpesa:" + strings.ToUpper(strings.TrimSpace(code))
}

// FulizaKey is the key for the Fuliza draw that shares a payment's code.
func FulizaKey(code string) string { return IdempotencyKey(code) + ":fuliza" }
