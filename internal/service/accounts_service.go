package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"strings"

	"budgetapp/internal/apperr"
	"budgetapp/internal/constants"
	"budgetapp/internal/models"
	"budgetapp/internal/repository"

	"github.com/jackc/pgx/v5"
)

type AccountsService struct {
	accounts *repository.AccountsRepository
	log      *slog.Logger
}

func NewAccountsService(accounts *repository.AccountsRepository, log *slog.Logger) *AccountsService {
	return &AccountsService{
		accounts: accounts,
		log:      log.With("component", "service.accounts"),
	}
}

func (s *AccountsService) List(ctx context.Context, userID int) ([]models.Account, error) {
	accounts, err := s.accounts.ListAccountsByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list accounts (user=%d): %w", userID, err)
	}
	return accounts, nil
}

func (s *AccountsService) Create(ctx context.Context, userID int, in models.AccountInput) (*models.Account, error) {
	var err error
	in, err = normalizeAccountInput(in)
	if err != nil {
		return nil, err
	}
	if err := validateAccountInput(in); err != nil {
		return nil, err
	}
	if in.Lender == "fuliza" || in.Institution == "fuliza" {
		return nil, apperr.Validation("Fuliza isn't a separate account: it is tracked inside your M-Pesa account automatically")
	}

	initial := in.Balance
	if in.Type == "loan" {
		initial = -in.Balance // stored as negative: money owed
	}
	account, err := s.accounts.CreateAccount(ctx, userID, repository.NewAccount{
		Name:           in.Name,
		Type:           in.Type,
		Provider:       in.Provider,
		Institution:    in.Institution,
		Lender:         in.Lender,
		AccountNumber:  in.AccountNumber,
		InitialBalance: initial,
		Currency:       in.Currency,
	})
	if err != nil {
		if c := duplicateAccountConflict(err, in); c != nil {
			return nil, c
		}
		return nil, fmt.Errorf("create account (user=%d): %w", userID, err)
	}

	s.log.InfoContext(ctx, "account created",
		"user_id", userID,
		"account_id", account.ID,
		"name", account.Name,
		"type", account.Type,
		"currency", account.Currency,
	)
	return account, nil
}

func (s *AccountsService) Update(ctx context.Context, accountID, userID int, in models.AccountInput) (*models.Account, error) {
	var err error
	in, err = normalizeAccountInput(in)
	if err != nil {
		return nil, err
	}
	if err := validateAccountInput(in); err != nil {
		return nil, err
	}

	existing, err := s.accounts.GetAccountByID(ctx, accountID, userID)
	if err != nil {
		return nil, fmt.Errorf("update account (id=%d, user=%d): load: %w", accountID, userID, err)
	}
	if existing == nil {
		return nil, apperr.ErrNotFound
	}
	// Switching to or from "loan" would flip the sign convention of an
	// existing balance, so the type of a loan account is fixed.
	if (existing.Type == "loan") != (in.Type == "loan") {
		return nil, apperr.Validation("an account cannot be changed to or from a loan; create a new account instead")
	}

	account, err := s.accounts.UpdateAccount(ctx, accountID, userID, in.Name, in.Type, in.Provider, in.Institution, in.Lender, in.AccountNumber, in.Currency)
	if c := duplicateAccountConflict(err, in); c != nil {
		return nil, c
	}
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && account == nil) {
		return nil, apperr.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("update account (id=%d, user=%d): %w", accountID, userID, err)
	}

	s.log.InfoContext(ctx, "account updated",
		"user_id", userID,
		"account_id", account.ID,
		"name", account.Name,
		"type", account.Type,
	)
	return account, nil
}

func (s *AccountsService) Delete(ctx context.Context, userID int, accountID int) error {
	err := s.accounts.DeleteAccount(ctx, userID, accountID)
	if err != nil {
		return fmt.Errorf("delete account (id=%d, user=%d): %w", accountID, userID, err)
	}

	s.log.InfoContext(ctx, "account deleted",
		"user_id", userID,
		"account_id", accountID,
	)
	return nil
}

func validateAccountInput(in models.AccountInput) error {
	if in.Name == "" {
		return apperr.ErrAccountNameRequired
	}
	if in.Institution != "" && !institutionKeyRE.MatchString(in.Institution) {
		return apperr.Validation("invalid institution")
	}
	if in.Type == "" {
		return apperr.ErrInvalidAccountType
	}
	if !constants.AllowedAccountTypes[in.Type] {
		return apperr.ErrUnsupportedAccountType
	}
	if in.Type == "mobile_money" {
		if in.Provider != "" && !constants.AllowedMobileMoneyProviders[in.Provider] {
			return apperr.ErrUnsupportedAccountType
		}
	} else if in.Provider != "" {
		return apperr.ErrUnsupportedAccountType
	}
	if in.Type == "loan" {
		if in.Lender == "" {
			return apperr.Validation("lender is required for loan accounts")
		}
	} else if in.Lender != "" {
		return apperr.Validation("lender is only allowed on loan accounts")
	}
	if in.Balance < 0 {
		return apperr.ErrInvalidBalance
	}
	if in.Currency == "" {
		return apperr.ErrUnsupportedCurrency
	}
	if !constants.AllowedCurrencies[in.Currency] {
		return apperr.ErrUnsupportedCurrency
	}
	return nil
}

// normalizeAccountInput keeps provider-specific mobile money labels compatible
// with clients that send them as the account type.
func normalizeAccountInput(in models.AccountInput) (models.AccountInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Lender = strings.ToLower(strings.TrimSpace(in.Lender))
	in.Institution = strings.ToLower(strings.TrimSpace(in.Institution))
	switch in.Type {
	case "mpesa", "airtel_money":
		provider := in.Type
		if in.Provider != "" && in.Provider != provider {
			return in, apperr.ErrUnsupportedAccountType
		}
		in.Type = "mobile_money"
		in.Provider = provider
	}
	// A mobile money institution fixes the type and provider.
	if constants.AllowedMobileMoneyProviders[in.Institution] {
		if in.Type != "" && in.Type != "mobile_money" || in.Provider != "" && in.Provider != in.Institution {
			return in, apperr.ErrUnsupportedAccountType
		}
		in.Type, in.Provider = "mobile_money", in.Institution
	}
	if in.Institution == "" {
		switch {
		case in.Provider != "":
			in.Institution = in.Provider
		case in.Type == "loan" && in.Lender != "":
			in.Institution = in.Lender
		case in.Type == "cash":
			in.Institution = "cash"
		}
	}
	if in.AccountNumber != nil {
		// "0797 890 877" and "0797-890-877" are the same number.
		n := accountNumberSpaceRE.ReplaceAllString(*in.AccountNumber, "")
		if n == "" {
			in.AccountNumber = nil
		} else {
			in.AccountNumber = &n
		}
	}
	if in.Name == "" && in.Institution != "" {
		in.Name = institutionLabel(in.Institution)
		if in.AccountNumber != nil {
			n := *in.AccountNumber
			if len(n) > 4 {
				n = n[len(n)-4:]
			}
			in.Name += " ·· " + n
		}
	}
	return in, nil
}

var (
	institutionKeyRE     = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)
	accountNumberSpaceRE = regexp.MustCompile(`[\s-]+`)
)

// Display names for institution keys, used when the client sends no name.
// Unknown keys fall back to the key itself ("sacco_x" -> "Sacco X").
var institutionLabels = map[string]string{
	"mpesa": "M-Pesa", "airtel_money": "Airtel Money", "cash": "Cash", "mshwari": "M-Shwari",
	"kcb": "KCB", "equity": "Equity Bank", "coop": "Co-op Bank", "absa": "Absa", "stanbic": "Stanbic",
	"ncba": "NCBA", "dtb": "DTB", "family": "Family Bank", "im": "I&M Bank",
}

func institutionLabel(key string) string {
	if label, ok := institutionLabels[key]; ok {
		return label
	}
	words := strings.Fields(strings.ReplaceAll(key, "_", " "))
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// duplicateAccountConflict turns a duplicate-number error into a 409 the
// user can act on; it returns nil for any other error.
func duplicateAccountConflict(err error, in models.AccountInput) error {
	switch {
	case errors.Is(err, repository.ErrDuplicateAccountNumber):
		number := ""
		if in.AccountNumber != nil {
			number = " " + *in.AccountNumber
		}
		where := "this institution"
		if in.Institution != "" {
			where = institutionLabel(in.Institution)
		}
		return apperr.Conflict(fmt.Sprintf("You already have an account with number%s at %s.", number, where))
	case errors.Is(err, repository.ErrDuplicateSystemAccount):
		return apperr.Conflict("This account already exists.")
	}
	return nil
}

// SetOpeningBalance sets where an account starts before its first imported
// transaction. Only allowed while the account has no transactions, so it can
// never rewrite history. Loan accounts are excluded (their sign differs).
func (s *AccountsService) SetOpeningBalance(ctx context.Context, userID, accountID int, balance float64) (*models.Account, error) {
	if math.IsNaN(balance) || math.IsInf(balance, 0) || balance < 0 {
		return nil, apperr.Validation("opening balance must be zero or more")
	}
	a, err := s.accounts.GetAccountByID(ctx, accountID, userID)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, apperr.ErrNotFound
	}
	if a.Type == "loan" {
		return nil, apperr.Validation("opening balance cannot be set on a loan account")
	}
	set, err := s.accounts.SetOpeningBalance(ctx, accountID, math.Round(balance*100)/100)
	if err != nil {
		return nil, err
	}
	if !set {
		return nil, apperr.Validation("this account already has transactions; its opening balance can no longer change")
	}
	s.log.InfoContext(ctx, "opening balance set", "user_id", userID, "account_id", accountID)
	return s.accounts.GetAccountByID(ctx, accountID, userID)
}
