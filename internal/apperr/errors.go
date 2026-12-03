// Package apperr defines sentinel errors shared across the service and
// handler layers, so handlers can map errors to HTTP status codes with
// errors.Is / errors.As instead of string matching.
package apperr

import (
	"errors"
)

var (
	ErrNotFound           = errors.New("resource not found")
	ErrDuplicateEmail     = errors.New("email already registered")
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrValidation         = errors.New("validation failed")
	ErrForbidden          = errors.New("forbidden")
	ErrInsufficientFunds  = errors.New("insufficient funds")
	ErrImportInProgress   = errors.New("an M-Pesa statement import is already in progress")

	ErrInvalidAccountName     = errors.New("invalid account name")
	ErrInvalidAccountType     = errors.New("invalid account type")
	ErrUnsupportedAccountType = errors.New("unsupported account type")
	ErrAccountNameRequired    = errors.New("account name is required")
	ErrInvalidBalance         = errors.New("invalid balance")
	ErrUnsupportedCurrency    = errors.New("unsupported currency")
)

// ValidationError carries a field-specific message while still satisfying
// errors.Is(err, ErrValidation) via Unwrap.
type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }
func (e *ValidationError) Unwrap() error { return ErrValidation }

// Validation is a convenience constructor for a ValidationError.
func Validation(msg string) error {
	return &ValidationError{Message: msg}
}

// ErrConflict marks a request that clashes with existing data (HTTP 409).
var ErrConflict = errors.New("conflict")

// ConflictError carries a user-facing message and satisfies
// errors.Is(err, ErrConflict).
type ConflictError struct {
	Message string
}

func (e *ConflictError) Error() string { return e.Message }
func (e *ConflictError) Unwrap() error { return ErrConflict }

// Conflict is a convenience constructor for a ConflictError.
func Conflict(msg string) error {
	return &ConflictError{Message: msg}
}
