// Package service holds business logic: validation, orchestration across
// repositories, and translating low-level errors into apperr sentinels.
// Handlers stay thin and never touch a repository directly.
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"budgetapp/internal/apperr"
	"budgetapp/internal/auth"
	"budgetapp/internal/models"
	"budgetapp/internal/repository"
)

type AuthService struct {
	users  *repository.UserRepository
	tokens *auth.TokenManager
	google *auth.GoogleVerifier
	log    *slog.Logger
}

func NewAuthService(users *repository.UserRepository, tokens *auth.TokenManager, google *auth.GoogleVerifier, log *slog.Logger) *AuthService {
	return &AuthService{
		users:  users,
		tokens: tokens,
		google: google,
		log:    log.With("component", "service.auth"),
	}
}

// GoogleLogin verifies a Google ID token and signs the user in, creating the
// account on first use. An existing email/password account with the same
// (Google-verified) email is linked rather than duplicated.
func (s *AuthService) GoogleLogin(ctx context.Context, credential string) (*models.User, string, error) {
	if !s.google.Configured() {
		return nil, "", auth.ErrGoogleNotConfigured
	}
	if strings.TrimSpace(credential) == "" {
		return nil, "", apperr.Validation("credential is required")
	}

	id, err := s.google.Verify(ctx, credential)
	if err != nil {
		s.log.WarnContext(ctx, "google token rejected", "error", err)
		return nil, "", apperr.ErrInvalidCredentials
	}

	user, err := s.users.FindByGoogleSub(ctx, id.Subject)
	if errors.Is(err, apperr.ErrNotFound) {
		email := strings.ToLower(strings.TrimSpace(id.Email))
		user, err = s.users.FindByEmail(ctx, email)
		switch {
		case err == nil:
			if err := s.users.LinkGoogle(ctx, user.ID, id.Subject); err != nil {
				return nil, "", fmt.Errorf("link google account: %w", err)
			}
		case errors.Is(err, apperr.ErrNotFound):
			name := strings.TrimSpace(id.Name)
			if name == "" {
				name = strings.Split(email, "@")[0]
			}
			user, err = s.users.CreateGoogleUser(ctx, email, name, id.Subject)
			if err != nil {
				return nil, "", fmt.Errorf("create google user: %w", err)
			}
		default:
			return nil, "", fmt.Errorf("find user by email: %w", err)
		}
	} else if err != nil {
		return nil, "", fmt.Errorf("find user by google sub: %w", err)
	}

	token, err := s.tokens.Generate(user.ID)
	if err != nil {
		return nil, "", fmt.Errorf("generate token: %w", err)
	}
	s.log.InfoContext(ctx, "user logged in with google", "user_id", user.ID)
	return user, token, nil
}

func (s *AuthService) Register(ctx context.Context, email, password, name string) (*models.User, string, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	name = strings.TrimSpace(name)

	if email == "" || password == "" || name == "" {
		return nil, "", apperr.Validation("email, password, and name are required")
	}
	if len(password) < 8 {
		return nil, "", apperr.Validation("password must be at least 8 characters")
	}

	hash, err := auth.HashPassword(password, s.log)
	if err != nil {
		return nil, "", fmt.Errorf("hash password: %w", err)
	}

	user, err := s.users.Create(ctx, email, hash, name)
	if err != nil {
		return nil, "", fmt.Errorf("create user: %w", err)
	}

	token, err := s.tokens.Generate(user.ID)
	if err != nil {
		return nil, "", fmt.Errorf("generate token: %w", err)
	}

	s.log.InfoContext(ctx, "user registered",
		"user_id", user.ID,
		"email", user.Email,
	)
	return user, token, nil
}

func (s *AuthService) Login(ctx context.Context, email, password string) (*models.User, string, error) {
	email = strings.TrimSpace(strings.ToLower(email))

	user, err := s.users.FindByEmail(ctx, email)
	if err != nil {
		// Deliberately the same error whether the email doesn't exist or
		// the password is wrong don't leak which one it was.
		s.log.WarnContext(ctx, "login failed", "email", email, "reason", "user not found")
		return nil, "", apperr.ErrInvalidCredentials
	}

	if user.PasswordHash == "" || !auth.CheckPassword(password, user.PasswordHash) {
		s.log.WarnContext(ctx, "login failed", "email", email, "reason", "password mismatch")
		return nil, "", apperr.ErrInvalidCredentials
	}

	token, err := s.tokens.Generate(user.ID)
	if err != nil {
		return nil, "", fmt.Errorf("generate token: %w", err)
	}

	s.log.InfoContext(ctx, "user logged in",
		"user_id", user.ID,
		"email", user.Email,
	)
	return user, token, nil
}

func (s *AuthService) GetByID(ctx context.Context, id int) (*models.User, error) {
	user, err := s.users.FindByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get user by id %d: %w", id, err)
	}
	return user, nil
}

func (s *AuthService) ResetPassword(ctx context.Context, email, newPassword string) error {
	email = strings.TrimSpace(strings.ToLower(email))

	if newPassword == "" {
		return apperr.Validation("New password is required")
	}
	if len(newPassword) < 8 {
		return apperr.Validation("New password must be at least 8 characters")
	}

	user, err := s.users.FindByEmail(ctx, email)
	if err != nil {
		return fmt.Errorf("reset password: find user %q: %w", email, err)
	}

	hash, err := auth.HashPassword(newPassword, s.log)
	if err != nil {
		return fmt.Errorf("reset password: hash password: %w", err)
	}

	err = s.users.ResetPassword(ctx, user.ID, hash)
	if err != nil {
		return fmt.Errorf("reset password: save: %w", err)
	}

	s.log.InfoContext(ctx, "password reset",
		"user_id", user.ID,
		"email", user.Email,
	)
	return nil
}

func (s *AuthService) ForgetPassword(ctx context.Context, email string) error {
	email = strings.TrimSpace(strings.ToLower(email))

	user, err := s.users.FindByEmail(ctx, email)
	if err != nil {
		return fmt.Errorf("forget password: find user %q: %w", email, err)
	}

	// Password reset token and email sending will be implemented here.
	s.log.InfoContext(ctx, "password reset requested",
		"user_id", user.ID,
		"email", user.Email,
	)
	return nil
}
