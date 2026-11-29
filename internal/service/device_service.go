package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"

	"budgetapp/internal/apperr"
	"budgetapp/internal/models"
	"budgetapp/internal/repository"
)

// DeviceTokenPrefix marks device tokens so they are recognisable in config
// and are never confused with JWTs.
const DeviceTokenPrefix = "mpd_"

const maxDevicesPerUser = 5

type DeviceService struct {
	devices  *repository.DeviceRepository
	accounts *repository.AccountsRepository
	log      *slog.Logger
}

func NewDeviceService(devices *repository.DeviceRepository, accounts *repository.AccountsRepository, log *slog.Logger) *DeviceService {
	return &DeviceService{devices: devices, accounts: accounts, log: log.With("component", "service.device")}
}

// HashDeviceToken is the only form in which tokens are stored.
func HashDeviceToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *DeviceService) Register(ctx context.Context, userID int, in models.DeviceInput) (*models.DeviceRegistration, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "Android phone"
	}
	if len(name) > 80 {
		name = name[:80]
	}
	var accountID *int
	if in.AccountID > 0 {
		a, err := s.accounts.GetAccountByID(ctx, in.AccountID, userID)
		if err != nil {
			return nil, err
		}
		if a == nil {
			return nil, apperr.ErrNotFound
		}
		if a.Provider != "mpesa" {
			return nil, apperr.Validation("choose an M-Pesa account for this phone")
		}
		accountID = &in.AccountID
	}
	existing, err := s.devices.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(existing) >= maxDevicesPerUser {
		return nil, apperr.Validation(fmt.Sprintf("you already have %d phones connected; disconnect one in Settings first", maxDevicesPerUser))
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("generate device token: %w", err)
	}
	token := DeviceTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)

	d, err := s.devices.Create(ctx, userID, name, HashDeviceToken(token), accountID)
	if err != nil {
		return nil, fmt.Errorf("create device: %w", err)
	}
	s.log.InfoContext(ctx, "device registered", "user_id", userID, "device_id", d.ID)
	return &models.DeviceRegistration{Device: *d, Token: token}, nil
}

func (s *DeviceService) List(ctx context.Context, userID int) ([]models.Device, error) {
	return s.devices.ListByUser(ctx, userID)
}

func (s *DeviceService) Revoke(ctx context.Context, userID, id int) error {
	ok, err := s.devices.Revoke(ctx, userID, id)
	if err != nil {
		return err
	}
	if !ok {
		return apperr.ErrNotFound
	}
	s.log.InfoContext(ctx, "device revoked", "user_id", userID, "device_id", id)
	return nil
}

// Authenticate returns the user and device for a token, or (0, nil) if the
// token is unknown or revoked.
func (s *DeviceService) Authenticate(ctx context.Context, token string) (int, *models.Device, error) {
	if !strings.HasPrefix(token, DeviceTokenPrefix) {
		return 0, nil, nil
	}
	return s.devices.Authenticate(ctx, HashDeviceToken(token))
}
