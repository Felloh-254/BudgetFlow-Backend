package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"budgetapp/internal/auth"
	"budgetapp/internal/models"

	"github.com/labstack/echo/v4"
)

// JWT returns an echo middleware that validates the Authorization header
// and stashes the user id on the context for handlers to read.
func JWT(tokens *auth.TokenManager, logger *slog.Logger) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			header := c.Request().Header.Get("Authorization")

			if header == "" || !strings.HasPrefix(header, "Bearer ") {
				logger.Warn("Missing or malformed token",
					"method", c.Request().Method,
					"path", c.Request().URL.Path,
				)
				return c.JSON(http.StatusUnauthorized, echo.Map{"error": "missing token"})
			}

			tokenStr := strings.TrimPrefix(header, "Bearer ")

			userID, err := tokens.Parse(tokenStr)
			if err != nil {
				logger.Warn("Invalid JWT token",
					"method", c.Request().Method,
					"path", c.Request().URL.Path,
				)
				return c.JSON(http.StatusUnauthorized, echo.Map{"error": "invalid or expired token"})
			}

			c.Set("user_id", userID)
			return next(c)
		}
	}
}

// DeviceAuthenticator resolves a device token to its user and device.
type DeviceAuthenticator interface {
	Authenticate(ctx context.Context, token string) (int, *models.Device, error)
}

// DeviceToken authenticates background sync from a phone using
// "Authorization: Device <token>". It sets user_id and device on the context.
// Device tokens are only accepted on the routes this middleware guards.
func DeviceToken(devices DeviceAuthenticator, logger *slog.Logger) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			header := c.Request().Header.Get("Authorization")
			token, ok := strings.CutPrefix(header, "Device ")
			if !ok || token == "" {
				return c.JSON(http.StatusUnauthorized, echo.Map{"error": "missing device token"})
			}
			userID, device, err := devices.Authenticate(c.Request().Context(), strings.TrimSpace(token))
			if err != nil {
				logger.Error("device auth failed", "error", err)
				return c.JSON(http.StatusInternalServerError, echo.Map{"error": "internal server error"})
			}
			if device == nil {
				logger.Warn("rejected device token", "path", c.Request().URL.Path)
				return c.JSON(http.StatusUnauthorized, echo.Map{"error": "device disconnected; connect this phone again in the app"})
			}
			c.Set("user_id", userID)
			c.Set("device", device)
			return next(c)
		}
	}
}
