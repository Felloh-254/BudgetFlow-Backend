package handler

import (
	"net/http"

	"budgetapp/internal/models"
	"budgetapp/internal/service"

	"github.com/labstack/echo/v4"
)

type DeviceHandler struct {
	devices *service.DeviceService
	mpesa   *service.MpesaService
}

func NewDeviceHandler(devices *service.DeviceService, mpesa *service.MpesaService) *DeviceHandler {
	return &DeviceHandler{devices: devices, mpesa: mpesa}
}

// Register handles POST /api/devices (JWT). The token is returned once.
func (h *DeviceHandler) Register(c echo.Context) error {
	var in models.DeviceInput
	if err := c.Bind(&in); err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "invalid request body"})
	}
	reg, err := h.devices.Register(c.Request().Context(), currentUserID(c), in)
	if err != nil {
		return respondError(c, err)
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusCreated, reg)
}

func (h *DeviceHandler) List(c echo.Context) error {
	list, err := h.devices.List(c.Request().Context(), currentUserID(c))
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, list)
}

func (h *DeviceHandler) Revoke(c echo.Context) error {
	id, err := pathID(c)
	if err != nil {
		return respondError(c, err)
	}
	if err := h.devices.Revoke(c.Request().Context(), currentUserID(c), id); err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, echo.Map{"message": "disconnected"})
}

func currentDevice(c echo.Context) *models.Device {
	d, _ := c.Get("device").(*models.Device)
	return d
}

// Ping handles GET /api/device/ping (device token): lets the phone check
// that its token still works.
func (h *DeviceHandler) Ping(c echo.Context) error {
	return c.JSON(http.StatusOK, currentDevice(c))
}

// Ingest handles POST /api/device/mpesa/messages (device token). It posts to
// the M-Pesa account chosen when the phone was connected.
func (h *DeviceHandler) Ingest(c echo.Context) error {
	var req models.MpesaIngestRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "invalid request body"})
	}
	if d := currentDevice(c); d != nil && d.AccountID != nil && req.AccountID == 0 {
		req.AccountID = *d.AccountID
	}
	resp, err := h.mpesa.Ingest(c.Request().Context(), currentUserID(c), req)
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, resp)
}
