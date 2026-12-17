package handler

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"budgetapp/internal/apperr"
	"budgetapp/internal/models"
	"budgetapp/internal/service"

	"github.com/labstack/echo/v4"
)

const maxMpesaStatementSize = 25 << 20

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

// ImportStatement handles POST /api/mpesa/statements.
func (h *MpesaHandler) ImportStatement(c echo.Context) error {
	file, _, err := c.Request().FormFile("file")
	if err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "a PDF statement file is required"})
	}
	defer file.Close()

	pdfData, err := io.ReadAll(io.LimitReader(file, maxMpesaStatementSize+1))
	if err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "could not read the uploaded statement"})
	}
	if len(pdfData) > maxMpesaStatementSize {
		return c.JSON(http.StatusRequestEntityTooLarge, echo.Map{"error": "statement PDF must be 25 MB or smaller"})
	}

	pin := c.FormValue("pin")
	if len(pin) > 128 {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "PDF PIN must be 128 characters or fewer"})
	}

	accountID := 0
	if rawAccountID := c.FormValue("account_id"); rawAccountID != "" {
		accountID, err = strconv.Atoi(rawAccountID)
		if err != nil || accountID <= 0 {
			return c.JSON(http.StatusBadRequest, echo.Map{"error": "invalid account_id"})
		}
	}

	job, err := h.mpesa.ImportStatement(
		c.Request().Context(),
		currentUserID(c),
		accountID,
		pdfData,
		pin,
	)
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusAccepted, job)
}

// GetStatementImport handles GET /api/mpesa/statements/:id (poll for progress).
func (h *MpesaHandler) GetStatementImport(c echo.Context) error {
	id, err := pathID(c)
	if err != nil {
		return respondError(c, err)
	}
	job, err := h.mpesa.GetImport(c.Request().Context(), currentUserID(c), id)
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, job)
}

// ListStatementImports handles GET /api/mpesa/statements (recent imports,
// newest first; an unfinished one is "queued" or "running").
func (h *MpesaHandler) ListStatementImports(c echo.Context) error {
	jobs, err := h.mpesa.ListImports(c.Request().Context(), currentUserID(c))
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, echo.Map{"imports": jobs})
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

// Refresh handles POST /api/mpesa/refresh.
func (h *MpesaHandler) Refresh(c echo.Context) error {
	resp, err := h.mpesa.Refresh(c.Request().Context(), currentUserID(c))
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, resp)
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
