package models

import (
	"encoding/json"
	"time"
)

// IncomingSMS is one message the phone forwards. Only messages from the
// MPESA sender are accepted; the body is parsed and then discarded.
type IncomingSMS struct {
	Sender     string    `json:"sender"`
	Body       string    `json:"body"`
	ReceivedAt time.Time `json:"received_at"`
}

// MpesaIngestRequest is the batch body for POST /api/mpesa/messages.
type MpesaIngestRequest struct {
	// AccountID is the M-Pesa account to post to. Optional when the user
	// has exactly one M-Pesa account.
	AccountID int           `json:"account_id,omitempty"`
	Messages  []IncomingSMS `json:"messages"`
}

// Ingest result statuses.
const (
	IngestPosted      = "posted"      // recorded in the ledger
	IngestDuplicate   = "duplicate"   // already recorded (SMS, PDF statement, Daraja, ...)
	IngestReview      = "review"      // waiting in the review inbox
	IngestWaiting     = "waiting"     // needs an earlier message first (e.g. not enough balance yet)
	IngestReversed    = "reversed"    // reversal applied to the original transaction
	IngestIgnored     = "ignored"     // not a transaction (promo, failed attempt) or ignored by a rule
	IngestUnparseable = "unparseable" // looks like a transaction but the format is unknown; keep on device
	IngestRejected    = "rejected"    // not from the MPESA sender; never processed
)

// MpesaIngestResult reports what happened to one message, in request order.
type MpesaIngestResult struct {
	Index         int    `json:"index"`
	Status        string `json:"status"`
	Code          string `json:"code,omitempty"`
	Kind          string `json:"kind,omitempty"`
	TransactionID int    `json:"transaction_id,omitempty"`
	PendingID     int    `json:"pending_id,omitempty"`
	Detail        string `json:"detail,omitempty"`
	// Retryable: the message was understood but saving it failed for a
	// temporary reason; send it again.
	Retryable bool `json:"retryable,omitempty"`
}

// MpesaIngestResponse summarises a batch.
type MpesaIngestResponse struct {
	Results []MpesaIngestResult `json:"results"`
	// Retried counts earlier "waiting" items that posted during this batch.
	Retried int `json:"retried"`
	// Drift is the app balance minus the latest SMS balance for the M-Pesa
	// account, when known. Non-zero means something is missing or extra.
	Drift *float64 `json:"drift,omitempty"`
}

// Statement import job statuses.
const (
	ImportQueued  = "queued"
	ImportRunning = "running"
	ImportDone    = "done"
	ImportFailed  = "failed"
)

// MpesaImportJob is a PDF statement import running in the background.
// Counters say what happened to each processed row; rows sent to the review
// inbox are listed there as usual.
type MpesaImportJob struct {
	ID          int        `json:"id"`
	AccountID   int        `json:"account_id"`
	Status      string     `json:"status"`
	Total       int        `json:"total"`
	Processed   int        `json:"processed"`
	SkippedRows int        `json:"skipped_rows"`
	Posted      int        `json:"posted"`    // includes applied reversals
	Duplicate   int        `json:"duplicate"` // already recorded before
	Review      int        `json:"review"`    // sent to the review inbox
	Waiting     int        `json:"waiting"`   // need an earlier transaction first
	Ignored     int        `json:"ignored"`
	Failed      int        `json:"failed"` // could not be recorded; see server logs
	Retried     int        `json:"retried"`
	Drift       *float64   `json:"drift,omitempty"`
	Error       string     `json:"error,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

// Count adds one processed row's outcome to the job counters.
func (j *MpesaImportJob) Count(status string) {
	switch status {
	case IngestPosted, IngestReversed:
		j.Posted++
	case IngestDuplicate:
		j.Duplicate++
	case IngestReview:
		j.Review++
	case IngestWaiting:
		j.Waiting++
	case IngestIgnored:
		j.Ignored++
	default:
		j.Failed++
	}
}

// MpesaPending is an item in the review inbox.
type MpesaPending struct {
	ID         int             `json:"id"`
	AccountID  int             `json:"account_id"`
	Code       string          `json:"code"`
	Kind       string          `json:"kind"`
	Reason     string          `json:"reason"` // review | waiting
	Detail     string          `json:"detail"`
	Message    json.RawMessage `json:"message"` // parsed fields (mpesa.Message); never the raw source text
	OccurredAt time.Time       `json:"occurred_at"`
	CreatedAt  time.Time       `json:"created_at"`
	// Suggestion is the treatment the server would apply, for the UI to prefill.
	Suggestion *MpesaPosting `json:"suggestion,omitempty"`
}

// MpesaPosting describes how a parsed message becomes a ledger transaction.
type MpesaPosting struct {
	Type          string  `json:"type"` // income | expense | transfer
	Title         string  `json:"title"`
	Category      string  `json:"category,omitempty"`
	Amount        float64 `json:"amount"`
	Fee           float64 `json:"fee"`
	AccountID     int     `json:"account_id,omitempty"`
	FromAccountID int     `json:"from_account_id,omitempty"`
	ToAccountID   int     `json:"to_account_id,omitempty"`
	Date          string  `json:"date"`
	Note          string  `json:"note,omitempty"`
}

// MpesaApproveInput confirms a review item, optionally overriding the
// suggestion and remembering the choice as a rule.
type MpesaApproveInput struct {
	Title    string `json:"title,omitempty"`
	Category string `json:"category,omitempty"`
	// AccountMovement records an incoming/outgoing side of an internal transfer
	// on this M-Pesa line without linking it to another account.
	AccountMovement string `json:"account_movement,omitempty"` // in | out
	// TransferAccountID turns the item into a transfer to/from one of the
	// user's own accounts (e.g. a loan account, a bank Paybill).
	TransferAccountID int `json:"transfer_account_id,omitempty"`
	// FundraiserID records the item in a fundraiser you organise instead:
	// money in becomes a contribution, money out an expense.
	FundraiserID int  `json:"fundraiser_id,omitempty"`
	Remember     bool `json:"remember,omitempty"`
}

// MpesaRule is a saved "always treat this counterparty like this" rule.
type MpesaRule struct {
	ID              int       `json:"id"`
	MatchKind       string    `json:"match_kind"`  // counterparty | paybill_account
	MatchValue      string    `json:"match_value"` // upper-case name, or NAME|ACCOUNT
	Action          string    `json:"action"`      // categorize | transfer | review | ignore
	Category        string    `json:"category,omitempty"`
	Title           string    `json:"title,omitempty"`
	TargetAccountID *int      `json:"target_account_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

// MpesaSettings are per-user ingest preferences.
type MpesaSettings struct {
	ReviewAll bool `json:"review_all"`
}
