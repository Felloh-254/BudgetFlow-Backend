package handler

import (
	"errors"
	"io"
	"net/http"

	"budgetapp/internal/statement"

	"github.com/labstack/echo/v4"
)

// ExtractStatementTable handles POST /api/statements/extract. It reads the
// transaction table from a bank statement PDF and returns it as headers and
// rows; the file and password are discarded after the request.
func ExtractStatementTable(c echo.Context) error {
	file, _, err := c.Request().FormFile("file")
	if err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "a PDF statement file is required"})
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxMpesaStatementSize+1))
	if err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "could not read the uploaded statement"})
	}
	if len(data) > maxMpesaStatementSize {
		return c.JSON(http.StatusRequestEntityTooLarge, echo.Map{"error": "statement PDF must be 25 MB or smaller"})
	}
	password := c.FormValue("password")
	if len(password) > 128 {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "PDF password must be 128 characters or fewer"})
	}

	table, err := statement.ExtractTable(data, password)
	switch {
	case err == nil:
		return c.JSON(http.StatusOK, table)
	case errors.Is(err, statement.ErrInvalidPassword):
		return c.JSON(http.StatusUnprocessableEntity, echo.Map{"error": "This PDF is password protected. Enter the correct password.", "code": "password"})
	case errors.Is(err, statement.ErrNoText), errors.Is(err, statement.ErrNoTable), errors.Is(err, statement.ErrUnreadable):
		return c.JSON(http.StatusUnprocessableEntity, echo.Map{"error": err.Error()})
	default:
		return respondError(c, err)
	}
}
