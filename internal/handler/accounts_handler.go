package handler

import (
	"net/http"
	"strconv"

	"budgetapp/internal/models"
	"budgetapp/internal/service"

	"github.com/labstack/echo/v4"
)

type AccountHandler struct {
	accounts *service.AccountsService
}

func NewAccountsHandler(accounts *service.AccountsService) *AccountHandler {
	return &AccountHandler{
		accounts: accounts,
	}
}

func (h *AccountHandler) ListAccounts(c echo.Context) error {
	userID := currentUserID(c)

	accounts, err := h.accounts.List(c.Request().Context(), userID)
	if err != nil {
		return respondError(c, err)
	}

	return c.JSON(http.StatusOK, accounts)
}

func (h *AccountHandler) CreateAccount(c echo.Context) error {
	userID := currentUserID(c)

	var in models.AccountInput
	if err := c.Bind(&in); err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "invalid request body"})
	}

	account, err := h.accounts.Create(c.Request().Context(), userID, in)
	if err != nil {
		return respondError(c, err)
	}

	return c.JSON(http.StatusCreated, account)
}

func (h *AccountHandler) UpdateAccount(c echo.Context) error {
	userID := currentUserID(c)

	accountID, err := parseIDParam(c, "id")
	if err != nil || accountID <= 0 {
		return respondClientError(c, http.StatusBadRequest, "invalid account id", err)
	}

	var in models.AccountInput
	if err := c.Bind(&in); err != nil {
		return respondClientError(c, http.StatusBadRequest, "invalid request body", err)
	}

	account, err := h.accounts.Update(c.Request().Context(), accountID, userID, in)
	if err != nil {
		return respondError(c, err)
	}

	return c.JSON(http.StatusOK, account)
}

func (h *AccountHandler) DeleteAccount(c echo.Context) error {
	userID := currentUserID(c)

	accountID, err := parseIDParam(c, "id")
	if err != nil {
		return c.JSON(
			http.StatusBadRequest,
			echo.Map{"error": "invalid account id"},
		)
	}

	err = h.accounts.Delete(c.Request().Context(), userID, accountID)
	if err != nil {
		return respondError(c, err)
	}

	return c.NoContent(http.StatusNoContent)
}

func parseIDParam(c echo.Context, name string) (int, error) {
	value := c.Param(name)
	id, err := strconv.Atoi(value)
	if err != nil {
		return 0, err
	}
	return id, nil
}

// SetOpeningBalance handles PUT /api/accounts/:id/opening-balance.
func (h *AccountHandler) SetOpeningBalance(c echo.Context) error {
	accountID, err := parseIDParam(c, "id")
	if err != nil || accountID <= 0 {
		return respondClientError(c, http.StatusBadRequest, "invalid account id", err)
	}
	var in struct {
		Balance *float64 `json:"balance"`
	}
	if err := c.Bind(&in); err != nil || in.Balance == nil {
		return respondClientError(c, http.StatusBadRequest, "balance is required", err)
	}
	account, err := h.accounts.SetOpeningBalance(c.Request().Context(), currentUserID(c), accountID, *in.Balance)
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, account)
}
