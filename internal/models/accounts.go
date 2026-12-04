package models

import (
	"time"
)

type Account struct {
	ID                int     `json:"id"`
	UserID            int     `json:"user_id"`
	Name              string  `json:"name"`
	Type              string  `json:"type"`
	Provider          string  `json:"provider,omitempty"`
	Institution       string  `json:"institution,omitempty"`        // "kcb", "equity", "mpesa", "cash"...
	Lender            string  `json:"lender,omitempty"`             // loan accounts: lender key, e.g. "fuliza"
	SystemKey         string  `json:"system_key,omitempty"`         // set on accounts the app created for you
	ParentAccountID   *int    `json:"parent_account_id,omitempty"`  // internal liability attached to a wallet, such as Fuliza
	FulizaOutstanding float64 `json:"fuliza_outstanding,omitempty"` // debt attached to this M-Pesa line
	InvestedBalance   float64 `json:"invested_balance,omitempty"`   // total in Ziidi, M-Shwari... from this line
	// Balances kept inside this account (Fuliza, Ziidi, M-Shwari...), shown
	// on its card rather than as accounts of their own.
	Linked        []LinkedBalance `json:"linked,omitempty"`
	AccountNumber *string         `json:"account_number"`
	Balance       float64         `json:"balance"` // sourced from account_balances table; negative = owed (loans)
	// Latest balance the provider reported (from SMS). Compare with Balance
	// to detect drift between the app and the real account.
	ReportedBalance *float64   `json:"reported_balance,omitempty"`
	ReportedAt      *time.Time `json:"reported_at,omitempty"`
	// Money in this account that belongs to fundraisers you organise
	// (contributions received on your own M-Pesa). It is part of the real
	// balance the SMS reports, but not your money.
	HeldBalance float64   `json:"held_balance,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	Currency    string    `json:"currency"`
}

// LinkedBalance is a balance tracked inside a wallet such as an M-Pesa line.
type LinkedBalance struct {
	ID      int     `json:"id"`
	Name    string  `json:"name"`
	Kind    string  `json:"kind"`    // "loan" (Fuliza: amount owed) or "investment" (amount invested)
	Balance float64 `json:"balance"` // loans: amount owed, as a positive number
}

type AccountInput struct {
	Name          string  `json:"name"`
	Type          string  `json:"type"`
	Provider      string  `json:"provider,omitempty"`
	Institution   string  `json:"institution,omitempty"` // "kcb", "equity", "mpesa", "cash"...
	Lender        string  `json:"lender,omitempty"`      // loan accounts only
	AccountNumber *string `json:"account_number"`
	// Initial balance only; used when creating an account. For loans this is
	// the amount currently owed, entered as a positive number.
	Balance  float64 `json:"balance"`
	Currency string  `json:"currency"`
}

// AccountBalance represents the denormalized balance state
type AccountBalance struct {
	ID               int       `json:"id"`
	AccountID        int       `json:"account_id"`
	Balance          float64   `json:"balance"`
	LastUpdatedTxnID *int      `json:"last_updated_txn_id,omitempty"`
	Version          int       `json:"version"` // for optimistic locking
	UpdatedAt        time.Time `json:"updated_at"`
}
