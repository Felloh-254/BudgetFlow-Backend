package models

import "time"

// Fundraiser is a harambee run by an organizer. The app never holds money:
// it records what was collected into the organizer's own M-Pesa, Paybill,
// Till or bank, and what it was spent on.
type Fundraiser struct {
	ID                   int        `json:"id"`
	OwnerID              int        `json:"owner_id"`
	AccountID            int        `json:"account_id"`
	Title                string     `json:"title"`
	Description          string     `json:"description"`
	TargetAmount         float64    `json:"target_amount"`
	Deadline             *string    `json:"deadline,omitempty"` // YYYY-MM-DD
	Status               string     `json:"status"`             // active | closed
	Code                 string     `json:"code"`
	PublicSlug           string     `json:"public_slug"`
	PublicEnabled        bool       `json:"public_enabled"`
	ShowContributorNames bool       `json:"show_contributor_names"`
	CollectionMethod     string     `json:"collection_method"` // paybill | till | pochi | personal | bank | cash
	CollectionNumber     string     `json:"collection_number"`
	CollectionAccount    string     `json:"collection_account"`
	HeldInAccountID      *int       `json:"held_in_account_id,omitempty"`
	SMSCapture           string     `json:"sms_capture"` // off | pledgers | all
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
	Role                 string     `json:"role,omitempty"` // caller's role
	Stats                *FundStats `json:"stats,omitempty"`
}

// FundStats is the at-a-glance accountability summary.
type FundStats struct {
	Raised          float64 `json:"raised"`
	Spent           float64 `json:"spent"` // expenses including fees
	Balance         float64 `json:"balance"`
	Pledged         float64 `json:"pledged"`
	PledgedPaid     float64 `json:"pledged_paid"` // paid towards pledges (capped per pledge)
	Outstanding     float64 `json:"outstanding"`  // pledged but not yet paid
	Contributions   int     `json:"contributions"`
	Contributors    int     `json:"contributors"`
	Unmatched       int     `json:"unmatched"` // contributions not linked to a pledge
	PledgesFull     int     `json:"pledges_full"`
	PledgesPartial  int     `json:"pledges_partial"`
	PledgesUnpaid   int     `json:"pledges_unpaid"`
	PercentOfTarget float64 `json:"percent_of_target"`
}

type FundraiserInput struct {
	Title                string  `json:"title"`
	Description          string  `json:"description"`
	TargetAmount         float64 `json:"target_amount"`
	Deadline             string  `json:"deadline,omitempty"`
	Status               string  `json:"status,omitempty"`
	CollectionMethod     string  `json:"collection_method,omitempty"`
	CollectionNumber     string  `json:"collection_number,omitempty"`
	CollectionAccount    string  `json:"collection_account,omitempty"`
	HeldInAccountID      int     `json:"held_in_account_id,omitempty"`
	SMSCapture           string  `json:"sms_capture,omitempty"`
	PublicEnabled        *bool   `json:"public_enabled,omitempty"`
	ShowContributorNames *bool   `json:"show_contributor_names,omitempty"`
}

type FundMember struct {
	UserID  int       `json:"user_id"`
	Name    string    `json:"name"`
	Email   string    `json:"email"`
	Role    string    `json:"role"`
	AddedAt time.Time `json:"added_at"`
}

type FundMemberInput struct {
	Email string `json:"email"`
	Role  string `json:"role"` // treasurer
}

type Pledge struct {
	ID        int       `json:"id"`
	Name      string    `json:"name"`
	Phone     string    `json:"phone"`
	Amount    float64   `json:"amount"`
	Ref       string    `json:"ref"`
	Note      string    `json:"note"`
	CreatedAt time.Time `json:"created_at"`
	Paid      float64   `json:"paid"`
	Status    string    `json:"status"` // paid | partial | unpaid
}

type PledgeInput struct {
	Name   string  `json:"name"`
	Phone  string  `json:"phone"`
	Amount float64 `json:"amount"`
	Note   string  `json:"note"`
}

type Contribution struct {
	ID              int       `json:"id"`
	TransactionID   int       `json:"transaction_id"`
	PledgeID        *int      `json:"pledge_id,omitempty"`
	PledgeName      string    `json:"pledge_name,omitempty"`
	MatchType       string    `json:"match_type,omitempty"`
	Amount          float64   `json:"amount"`
	ContributorName string    `json:"contributor_name"`
	Phone           string    `json:"phone"`
	Method          string    `json:"method"`
	MpesaCode       string    `json:"mpesa_code,omitempty"`
	AccountRef      string    `json:"account_ref,omitempty"`
	Source          string    `json:"source"`
	ContributedAt   time.Time `json:"contributed_at"`
	CreatedAt       time.Time `json:"created_at"`
}

type ContributionInput struct {
	Amount          float64 `json:"amount"`
	ContributorName string  `json:"contributor_name"`
	Phone           string  `json:"phone"`
	Method          string  `json:"method"` // mpesa | cash | bank | other
	MpesaCode       string  `json:"mpesa_code"`
	AccountRef      string  `json:"account_ref"`
	Date            string  `json:"date"` // YYYY-MM-DD, default today
	PledgeID        int     `json:"pledge_id,omitempty"`
}

type FundExpense struct {
	ID            int       `json:"id"`
	TransactionID int       `json:"transaction_id"`
	Amount        float64   `json:"amount"`
	Fee           float64   `json:"fee"`
	Description   string    `json:"description"`
	PaidTo        string    `json:"paid_to"`
	SpentOn       string    `json:"spent_on"`
	ReceiptURL    string    `json:"receipt_url"`
	Notes         string    `json:"notes"`
	MpesaCode     string    `json:"mpesa_code,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type FundExpenseInput struct {
	Amount      float64 `json:"amount"`
	Fee         float64 `json:"fee"`
	Description string  `json:"description"`
	PaidTo      string  `json:"paid_to"`
	SpentOn     string  `json:"spent_on"`
	ReceiptURL  string  `json:"receipt_url"`
	Notes       string  `json:"notes"`
	MpesaCode   string  `json:"mpesa_code"`
}

// FromTransactionInput moves an already-recorded personal transaction (for
// example an M-Pesa SMS) into a fundraiser's books.
type FromTransactionInput struct {
	TransactionID int `json:"transaction_id"`
}

type MatchInput struct {
	PledgeID int `json:"pledge_id"` // 0 to unmatch
}

// FundraiserDetail is everything the organizer page needs in one call.
type FundraiserDetail struct {
	Fundraiser    Fundraiser     `json:"fundraiser"`
	Members       []FundMember   `json:"members"`
	Pledges       []Pledge       `json:"pledges"`
	Contributions []Contribution `json:"contributions"`
	Expenses      []FundExpense  `json:"expenses"`
}
