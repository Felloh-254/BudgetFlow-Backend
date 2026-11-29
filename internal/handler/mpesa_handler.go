package handler

import (
	"errors"
	"net/http"
	"strconv"

	"budgetapp/internal/apperr"
	"budgetapp/internal/models"
	"budgetapp/internal/service"

	"github.com/labstack/echo/v4"
)

// MpesaHandler exposes SMS ingest, the review inbox, rules and settings.
// It never logs message bodies.
type MpesaHandler struct {
	mpesa *service.MpesaService
}

func NewMpesaHandler(mpesa *service.MpesaService) *MpesaHandler {
	return &MpesaHandler{mpesa: mpesa}
}

func pathID(c echo.Context) (int, error) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		return 0, apperr.Validation("invalid id")
	}
	return id, nil
}

// Ingest handles POST /api/mpesa/messages.
func (h *MpesaHandler) Ingest(c echo.Context) error {
	var req models.MpesaIngestRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "invalid request body"})
	}
	resp, err := h.mpesa.Ingest(c.Request().Context(), currentUserID(c), req)
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *MpesaHandler) ListPending(c echo.Context) error {
	items, err := h.mpesa.ListPending(c.Request().Context(), currentUserID(c))
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, items)
}

func (h *MpesaHandler) Approve(c echo.Context) error {
	id, err := pathID(c)
	if err != nil {
		return respondError(c, err)
	}
	var in models.MpesaApproveInput
	if err := c.Bind(&in); err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "invalid request body"})
	}
	res, err := h.mpesa.Approve(c.Request().Context(), currentUserID(c), id, in)
	if errors.Is(err, apperr.ErrInsufficientFunds) {
		return c.JSON(http.StatusConflict, echo.Map{
			"error":  "Not enough balance in the app to record this yet. Record the earlier transaction or adjust the M-Pesa balance first.",
			"result": res,
		})
	}
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, res)
}

func (h *MpesaHandler) Dismiss(c echo.Context) error {
	id, err := pathID(c)
	if err != nil {
		return respondError(c, err)
	}
	if err := h.mpesa.Dismiss(c.Request().Context(), currentUserID(c), id); err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, echo.Map{"message": "dismissed"})
}

func (h *MpesaHandler) ListRules(c echo.Context) error {
	rules, err := h.mpesa.ListRules(c.Request().Context(), currentUserID(c))
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, rules)
}

func (h *MpesaHandler) SaveRule(c echo.Context) error {
	var in models.MpesaRule
	if err := c.Bind(&in); err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "invalid request body"})
	}
	rule, err := h.mpesa.SaveRule(c.Request().Context(), currentUserID(c), in)
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, rule)
}

func (h *MpesaHandler) DeleteRule(c echo.Context) error {
	id, err := pathID(c)
	if err != nil {
		return respondError(c, err)
	}
	if err := h.mpesa.DeleteRule(c.Request().Context(), currentUserID(c), id); err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, echo.Map{"message": "deleted"})
}

func (h *MpesaHandler) GetSettings(c echo.Context) error {
	s, err := h.mpesa.GetSettings(c.Request().Context(), currentUserID(c))
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, s)
}

func (h *MpesaHandler) PutSettings(c echo.Context) error {
	var in models.MpesaSettings
	if err := c.Bind(&in); err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "invalid request body"})
	}
	s, err := h.mpesa.SetSettings(c.Request().Context(), currentUserID(c), in)
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, s)
}

// Adjust handles POST /api/mpesa/accounts/:id/adjust.
func (h *MpesaHandler) Adjust(c echo.Context) error {
	id, err := pathID(c)
	if err != nil {
		return respondError(c, err)
	}
	resp, err := h.mpesa.AdjustToReported(c.Request().Context(), currentUserID(c), id)
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, resp)
}
