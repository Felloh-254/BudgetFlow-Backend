package models

import "time"

// Device is a phone allowed to submit M-Pesa SMS in the background.
type Device struct {
	ID         int        `json:"id"`
	Name       string     `json:"name"`
	AccountID  *int       `json:"account_id,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// DeviceInput registers a device.
type DeviceInput struct {
	Name      string `json:"name"`
	AccountID int    `json:"account_id,omitempty"`
}

// DeviceRegistration is returned once, at registration. The token is never
// shown again; the server keeps only its hash.
type DeviceRegistration struct {
	Device Device `json:"device"`
	Token  string `json:"token"`
}
