package models

import (
	"time"
)

// Transaction represents the financial event itself (income, expense, transfer)
type Transaction struct {
	ID              int       `json:"id"`
	UserID          int       `json:"user_id"`
	Type            string    `json:"type"` // "income" | "expense" | "transfer"
	Title           string    `json:"title"`
	Amount          float64   `json:"amount"`
	TrxCost         float64   `json:"transaction_cost"`
	Category        string    `json:"category,omitempty"`
	CategoryID      *int      `json:"category_id,omitempty"`
	AccountID       *int      `json:"account_id,omitempty"`
	AccountName     string    `json:"account_name,omitempty"`
	FromAccountID   *int      `json:"from_account_id,omitempty"`
	FromAccountName string    `json:"from_account_name,omitempty"`
	ToAccountID     *int      `json:"to_account_id,omitempty"`
	ToAccountName   string    `json:"to_account_name,omitempty"`
	Date            string    `json:"date"` // YYYY-MM-DD
	Note            string    `json:"note"`
	IdempotencyKey  *string   `json:"idempotency_key,omitempty"`
	Source          string    `json:"source"`                 // manual | sms | csv | daraja | recurring
	ExternalRef     string    `json:"external_ref,omitempty"` // M-Pesa transaction code
	FundraiserID    *int      `json:"fundraiser_id,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// TransactionFilter holds query parameters for filtering transactions.
type TransactionFilter struct {
	Limit      int
	Offset     int
	Month      string // YYYY-MM
	StartDate  string // YYYY-MM-DD
	EndDate    string // YYYY-MM-DD
	Type       string // "income", "expense", "transfer"
	CategoryID int
	AccountID  int
}

// UpdateTransactionInput allows updating transaction metadata.
type UpdateTransactionInput struct {
	Title    string `json:"title"`
	Date     string `json:"date"`
	Note     string `json:"note"`
	Category string `json:"category,omitempty"`
}

// LedgerEntry represents a single account movement
type LedgerEntry struct {
	ID            int       `json:"id"`
	TransactionID int       `json:"transaction_id"`
	AccountID     int       `json:"account_id"`
	Amount        float64   `json:"amount"`     // signed: positive for debit, negative for credit
	EntryType     string    `json:"entry_type"` // "debit" | "credit"
	CreatedAt     time.Time `json:"created_at"`
}

// TransactionDetail is the rich API response combining transaction, entries, and categories
type TransactionDetail struct {
	Transaction  Transaction    `json:"transaction"`
	Entries      []LedgerEntry  `json:"entries"`
	Categories   []Category     `json:"categories,omitempty"`
	AccountNames map[int]string `json:"account_names,omitempty"` // account_id -> account name for display
}

// TransactionInput for creating income/expense
// The IdempotencyKey is NOT expected in the JSON body, it comes from the header
type TransactionInput struct {
	Title     string  `json:"title"`
	Amount    float64 `json:"amount"`
	TrxCost   float64 `json:"transaction_cost"`
	Type      string  `json:"type"` // "income" | "expense"
	Category  string  `json:"category"`
	AccountID int     `json:"account_id"`
	Date      string  `json:"date"`
	Note      string  `json:"note"`
	Source    string  `json:"source,omitempty"` // clients may send "csv"; anything else is "manual"
	// IdempotencyKey is set by the handler from the header, not from JSON
	IdempotencyKey string `json:"-"`
}

// TransferInput for creating transfers between accounts
// The IdempotencyKey is NOT expected in the JSON body, it comes from the header
type TransferInput struct {
	Title         string  `json:"title"`
	Amount        float64 `json:"amount"`
	TrxCost       float64 `json:"transaction_cost"`
	FromAccountID int     `json:"from_account_id"`
	ToAccountID   int     `json:"to_account_id"`
	Date          string  `json:"date"`
	Note          string  `json:"note"`
	Source        string  `json:"source,omitempty"`
	// IdempotencyKey is set by the handler from the header, not from JSON
	IdempotencyKey string `json:"-"`
}

// AccountMovementInput records one side of a transfer imported from an
// individual account statement. Matching another account's statement is
// optional; each account balance can be reconciled independently.
type AccountMovementInput struct {
	Title     string `json:"title"`
	Amount    float64 `json:"amount"`
	AccountID int `json:"account_id"`
	Direction string `json:"direction"` // in | out
	Date      string `json:"date"`
	Note      string `json:"note"`
	Source    string `json:"source,omitempty"`
}
