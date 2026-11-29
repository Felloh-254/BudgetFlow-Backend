package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func newTestVerifier(t *testing.T, clientID string) (*GoogleVerifier, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kid": "test-kid",
			"kty": "RSA",
			"n":   base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(srv.Close)
	v := NewGoogleVerifier(clientID)
	v.certsURL = srv.URL
	return v, key
}

func sign(t *testing.T, key *rsa.PrivateKey, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = "test-kid"
	s, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func baseClaims() jwt.MapClaims {
	return jwt.MapClaims{
		"iss":            "https://accounts.google.com",
		"aud":            "client-123",
		"sub":            "1234567890",
		"email":          "jane@example.com",
		"email_verified": true,
		"name":           "Jane Doe",
		"exp":            time.Now().Add(time.Hour).Unix(),
	}
}

func TestGoogleVerifier(t *testing.T) {
	v, key := newTestVerifier(t, "client-123")
	ctx := context.Background()

	id, err := v.Verify(ctx, sign(t, key, baseClaims()))
	if err != nil {
		t.Fatalf("valid token rejected: %v", err)
	}
	if id.Subject != "1234567890" || id.Email != "jane@example.com" || id.Name != "Jane Doe" {
		t.Fatalf("unexpected identity: %+v", id)
	}

	cases := map[string]func(jwt.MapClaims){
		"wrong audience": func(c jwt.MapClaims) { c["aud"] = "someone-else" },
		"wrong issuer":   func(c jwt.MapClaims) { c["iss"] = "https://evil.example" },
		"expired":        func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() },
		"unverified":     func(c jwt.MapClaims) { c["email_verified"] = false },
		"missing sub":    func(c jwt.MapClaims) { delete(c, "sub") },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := baseClaims()
			mutate(c)
			if _, err := v.Verify(ctx, sign(t, key, c)); err == nil {
				t.Fatal("expected rejection")
			}
		})
	}

	t.Run("signed by another key", func(t *testing.T) {
		other, _ := rsa.GenerateKey(rand.Reader, 2048)
		if _, err := v.Verify(ctx, sign(t, other, baseClaims())); err == nil {
			t.Fatal("expected rejection")
		}
	})
}

func TestGoogleVerifierNotConfigured(t *testing.T) {
	if _, err := NewGoogleVerifier("").Verify(context.Background(), "x"); err != ErrGoogleNotConfigured {
		t.Fatalf("got %v", err)
	}
}
