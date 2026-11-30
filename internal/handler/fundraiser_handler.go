package handler

import (
	"net/http"
	"strconv"

	"budgetapp/internal/apperr"
	"budgetapp/internal/models"
	"budgetapp/internal/service"

	"github.com/labstack/echo/v4"
)

type FundraiserHandler struct {
	funds *service.FundraiserService
}

func NewFundraiserHandler(funds *service.FundraiserService) *FundraiserHandler {
	return &FundraiserHandler{funds: funds}
}

func intParam(c echo.Context, name string) (int, error) {
	v, err := strconv.Atoi(c.Param(name))
	if err != nil || v <= 0 {
		return 0, apperr.Validation("invalid " + name)
	}
	return v, nil
}

// withFund binds the :id path param and an optional JSON body, then runs fn.
func withFund[T any](c echo.Context, fn func(userID, id int, in T) (any, error)) error {
	id, err := intParam(c, "id")
	if err != nil {
		return respondError(c, err)
	}
	var in T
	if c.Request().ContentLength != 0 {
		if err := c.Bind(&in); err != nil {
			return c.JSON(http.StatusBadRequest, echo.Map{"error": "invalid request body"})
		}
	}
	out, err := fn(currentUserID(c), id, in)
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, out)
}

type none struct{}

func (h *FundraiserHandler) List(c echo.Context) error {
	list, err := h.funds.List(c.Request().Context(), currentUserID(c))
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, list)
}

func (h *FundraiserHandler) Create(c echo.Context) error {
	var in models.FundraiserInput
	if err := c.Bind(&in); err != nil {
		return c.JSON(http.StatusBadRequest, echo.Map{"error": "invalid request body"})
	}
	d, err := h.funds.Create(c.Request().Context(), currentUserID(c), in)
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusCreated, d)
}

func (h *FundraiserHandler) Get(c echo.Context) error {
	return withFund(c, func(uid, id int, _ none) (any, error) { return h.funds.Get(c.Request().Context(), uid, id) })
}

func (h *FundraiserHandler) Update(c echo.Context) error {
	return withFund(c, func(uid, id int, in models.FundraiserInput) (any, error) {
		return h.funds.Update(c.Request().Context(), uid, id, in)
	})
}

func (h *FundraiserHandler) Delete(c echo.Context) error {
	return withFund(c, func(uid, id int, _ none) (any, error) {
		return echo.Map{"message": "deleted"}, h.funds.Delete(c.Request().Context(), uid, id)
	})
}

func (h *FundraiserHandler) AddMember(c echo.Context) error {
	return withFund(c, func(uid, id int, in models.FundMemberInput) (any, error) {
		return h.funds.AddMember(c.Request().Context(), uid, id, in)
	})
}

func (h *FundraiserHandler) RemoveMember(c echo.Context) error {
	return withFund(c, func(uid, id int, _ none) (any, error) {
		mid, err := intParam(c, "userId")
		if err != nil {
			return nil, err
		}
		return echo.Map{"message": "removed"}, h.funds.RemoveMember(c.Request().Context(), uid, id, mid)
	})
}

func (h *FundraiserHandler) AddPledge(c echo.Context) error {
	return withFund(c, func(uid, id int, in models.PledgeInput) (any, error) {
		return h.funds.AddPledge(c.Request().Context(), uid, id, in)
	})
}

func (h *FundraiserHandler) UpdatePledge(c echo.Context) error {
	return withFund(c, func(uid, id int, in models.PledgeInput) (any, error) {
		pid, err := intParam(c, "pid")
		if err != nil {
			return nil, err
		}
		return h.funds.UpdatePledge(c.Request().Context(), uid, id, pid, in)
	})
}

func (h *FundraiserHandler) DeletePledge(c echo.Context) error {
	return withFund(c, func(uid, id int, _ none) (any, error) {
		pid, err := intParam(c, "pid")
		if err != nil {
			return nil, err
		}
		return h.funds.DeletePledge(c.Request().Context(), uid, id, pid)
	})
}

func (h *FundraiserHandler) AddContribution(c echo.Context) error {
	return withFund(c, func(uid, id int, in models.ContributionInput) (any, error) {
		return h.funds.AddContribution(c.Request().Context(), uid, id, in)
	})
}

func (h *FundraiserHandler) DeleteContribution(c echo.Context) error {
	return withFund(c, func(uid, id int, _ none) (any, error) {
		cid, err := intParam(c, "cid")
		if err != nil {
			return nil, err
		}
		return h.funds.DeleteContribution(c.Request().Context(), uid, id, cid)
	})
}

func (h *FundraiserHandler) Match(c echo.Context) error {
	return withFund(c, func(uid, id int, in models.MatchInput) (any, error) {
		cid, err := intParam(c, "cid")
		if err != nil {
			return nil, err
		}
		return h.funds.Match(c.Request().Context(), uid, id, cid, in)
	})
}

func (h *FundraiserHandler) AddExpense(c echo.Context) error {
	return withFund(c, func(uid, id int, in models.FundExpenseInput) (any, error) {
		return h.funds.AddExpense(c.Request().Context(), uid, id, in)
	})
}

func (h *FundraiserHandler) DeleteExpense(c echo.Context) error {
	return withFund(c, func(uid, id int, _ none) (any, error) {
		eid, err := intParam(c, "eid")
		if err != nil {
			return nil, err
		}
		return h.funds.DeleteExpense(c.Request().Context(), uid, id, eid)
	})
}

func (h *FundraiserHandler) MoveTransaction(c echo.Context) error {
	return withFund(c, func(uid, id int, in models.FromTransactionInput) (any, error) {
		return h.funds.MoveTransaction(c.Request().Context(), uid, id, in)
	})
}
