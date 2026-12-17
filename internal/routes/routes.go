// Package routes registers all API endpoints.
package routes

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"budgetapp/internal/auth"
	"budgetapp/internal/handler"
	appmw "budgetapp/internal/middleware"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

func RegisterPublicRoutes(
	e *echo.Echo,
	authHandler *handler.AuthHandler,
) {
	e.POST("/api/auth/register", authHandler.Register)
	e.POST("/api/auth/login", authHandler.Login)
	e.POST("/api/auth/google", authHandler.GoogleLogin)
	// PUT /api/password/reset was removed: it reset any account's password
	// from just an email address. It returns once an emailed, single-use
	// reset token flow exists.
	e.POST("/api/forgot-password", authHandler.ForgotPassword)
}

func RegisterProtectedRoutes(
	e *echo.Echo,
	tokens *auth.TokenManager,
	logger *slog.Logger,
	authHandler *handler.AuthHandler,
	budgetHandler *handler.BudgetHandler,
	accountHandler *handler.AccountHandler,
	categoryHandler *handler.CategoryHandler,
	transactionHandler *handler.TransactionHandler,
	summaryHandler *handler.SummaryHandler,
	goalHandler *handler.GoalHandler,
	recurringHandler *handler.RecurringHandler,
	mpesaHandler *handler.MpesaHandler,
	deviceHandler *handler.DeviceHandler,
	deviceAuth appmw.DeviceAuthenticator,
	fundHandler *handler.FundraiserHandler,
) {
	// ---- background sync from a connected phone (device token only) ----
	// Registered before the JWT group so these paths never fall through to it.
	dev := e.Group("/api/device", middleware.BodyLimit("512K"), appmw.DeviceToken(deviceAuth, logger))
	dev.GET("/ping", deviceHandler.Ping)
	dev.POST("/mpesa/messages", deviceHandler.Ingest)

	api := e.Group("/api", appmw.JWT(tokens, logger))

	api.GET("/me", authHandler.Me)

	api.GET("/categories", categoryHandler.List)

	// ---- budgets (per-month via ?month=YYYY-MM) ----
	api.GET("/budgets", budgetHandler.List)
	api.POST("/budgets", budgetHandler.Create)
	api.PUT("/budgets/:id", budgetHandler.Update)
	api.DELETE("/budgets/:id", budgetHandler.Delete)
	api.POST("/budgets/copy", budgetHandler.CopyFromPreviousMonth)

	// ---- accounts ----
	api.POST("/accounts", accountHandler.CreateAccount)
	api.GET("/accounts", accountHandler.ListAccounts)
	api.PUT("/accounts/:id", accountHandler.UpdateAccount)
	api.PUT("/accounts/:id/opening-balance", accountHandler.SetOpeningBalance)
	api.DELETE("/accounts/:id", accountHandler.DeleteAccount)

	// ---- transactions ----
	api.GET("/transactions", transactionHandler.List)
	api.GET("/transactions/:id", transactionHandler.GetByID)
	api.POST("/transactions", transactionHandler.Create)
	api.PUT("/transactions/:id", transactionHandler.Update)
	api.POST("/transactions/income", transactionHandler.CreateIncome)
	api.POST("/transactions/expense", transactionHandler.CreateExpense)
	api.POST("/transactions/transfer", transactionHandler.CreateTransfer)
	api.POST("/transactions/account-movement", transactionHandler.CreateAccountMovement)
	api.DELETE("/transactions/:id", transactionHandler.Delete)

	// ---- summary (per-month via ?month=YYYY-MM) ----
	api.GET("/summary", summaryHandler.Get)

	// PDF statements are larger than the SMS ingest payload and are handled
	// separately so the PIN and uploaded document are never bound as JSON.
	api.POST("/mpesa/statements", mpesaHandler.ImportStatement, middleware.BodyLimit("26M"))
	// Any bank's statement PDF -> a plain table the client maps to transactions.
	api.POST("/statements/extract", handler.ExtractStatementTable, middleware.BodyLimit("26M"))

	// ---- goals ----
	api.GET("/goals", goalHandler.List)
	api.POST("/goals", goalHandler.Create)
	api.PUT("/goals/:id", goalHandler.Update)
	api.POST("/goals/:id/contribute", goalHandler.Contribute)
	api.DELETE("/goals/:id", goalHandler.Delete)

	// ---- recurring ----
	api.GET("/recurring", recurringHandler.List)
	api.POST("/recurring", recurringHandler.Create)
	api.PUT("/recurring/:id", recurringHandler.Update)
	api.POST("/recurring/:id/pause", recurringHandler.SetActive(false))
	api.POST("/recurring/:id/resume", recurringHandler.SetActive(true))
	api.DELETE("/recurring/:id", recurringHandler.Delete)
	api.POST("/recurring/run", recurringHandler.RunDue)

	// ---- M-Pesa SMS ingest, review inbox, rules ----
	mp := api.Group("/mpesa", middleware.BodyLimit("512K"))
	mp.POST("/messages", mpesaHandler.Ingest)
	mp.GET("/statements", mpesaHandler.ListStatementImports)
	mp.GET("/statements/:id", mpesaHandler.GetStatementImport)
	mp.GET("/pending", mpesaHandler.ListPending)
	mp.POST("/pending/:id/approve", mpesaHandler.Approve)
	mp.DELETE("/pending/:id", mpesaHandler.Dismiss)
	mp.GET("/rules", mpesaHandler.ListRules)
	mp.POST("/rules", mpesaHandler.SaveRule)
	mp.DELETE("/rules/:id", mpesaHandler.DeleteRule)
	mp.GET("/settings", mpesaHandler.GetSettings)
	mp.PUT("/settings", mpesaHandler.PutSettings)
	mp.POST("/accounts/:id/adjust", mpesaHandler.Adjust)
	mp.POST("/refresh", mpesaHandler.Refresh)

	// ---- connected phones ----
	api.GET("/devices", deviceHandler.List)
	api.POST("/devices", deviceHandler.Register)
	api.DELETE("/devices/:id", deviceHandler.Revoke)

	// ---- fundraisers (harambee) ----
	fr := api.Group("/fundraisers")
	fr.GET("", fundHandler.List)
	fr.POST("", fundHandler.Create)
	fr.GET("/:id", fundHandler.Get)
	fr.PUT("/:id", fundHandler.Update)
	fr.DELETE("/:id", fundHandler.Delete)
	fr.POST("/:id/members", fundHandler.AddMember)
	fr.DELETE("/:id/members/:userId", fundHandler.RemoveMember)
	fr.POST("/:id/pledges", fundHandler.AddPledge)
	fr.PUT("/:id/pledges/:pid", fundHandler.UpdatePledge)
	fr.DELETE("/:id/pledges/:pid", fundHandler.DeletePledge)
	fr.POST("/:id/contributions", fundHandler.AddContribution)
	fr.DELETE("/:id/contributions/:cid", fundHandler.DeleteContribution)
	fr.POST("/:id/contributions/:cid/match", fundHandler.Match)
	fr.POST("/:id/expenses", fundHandler.AddExpense)
	fr.DELETE("/:id/expenses/:eid", fundHandler.DeleteExpense)
	fr.POST("/:id/move-transaction", fundHandler.MoveTransaction)
}

// RegisterMiddleware installs request id, logging, recovery and CORS.
// allowedOrigins comes from CORS_ORIGIN (comma separated); "*" allows any
// origin. The API uses bearer tokens, not cookies, so credentials are off.
// The Android app's WebView origins (Capacitor) are always allowed, so the
// app works without extra configuration. Only a page served from the user's
// own device can use them.
var appOrigins = []string{"https://localhost", "capacitor://localhost", "http://localhost:5173"}

func RegisterMiddleware(e *echo.Echo, allowedOrigins []string) {
	allowAll := false
	allowedOrigins = append(append([]string{}, allowedOrigins...), appOrigins...)
	allowed := make(map[string]bool, len(allowedOrigins))
	for _, o := range allowedOrigins {
		if o == "*" {
			allowAll = true
		}
		allowed[strings.TrimRight(o, "/")] = true
	}

	e.Use(middleware.RequestID())
	e.Use(middleware.LoggerWithConfig(middleware.LoggerConfig{Skipper: isKeepAlive}))
	e.Use(middleware.Recover())
	e.Use(middleware.CORSWithConfig(middleware.CORSConfig{
		AllowOriginFunc: func(origin string) (bool, error) {
			return allowAll || allowed[origin], nil
		},
		AllowMethods: []string{
			http.MethodGet,
			http.MethodPost,
			http.MethodPut,
			http.MethodDelete,
		},
		AllowHeaders: []string{
			echo.HeaderContentType,
			echo.HeaderAuthorization,
			"Idempotency-Key",
		},
		ExposeHeaders: []string{echo.HeaderXRequestID},
	}))
}

// keepAlivePaths are public, unauthenticated liveness endpoints meant for an
// external cron/uptime pinger to keep the host from idling to sleep. They
// deliberately never touch the database: pinging Neon every few minutes would
// keep its compute awake and burn the free-tier compute hours.
var keepAlivePaths = []string{"/healthz", "/ping"}

func RegisterHealthCheck(e *echo.Echo) {
	ok := func(c echo.Context) error {
		return c.JSON(http.StatusOK, echo.Map{"status": "ok"})
	}
	for _, p := range keepAlivePaths {
		e.GET(p, ok)
		// Many uptime services (e.g. UptimeRobot) send HEAD by default.
		e.HEAD(p, ok)
	}
}

// isKeepAlive reports whether a request is a keep-alive ping, so the request
// logger can skip it instead of writing a line every few minutes.
func isKeepAlive(c echo.Context) bool {
	path := c.Request().URL.Path
	for _, p := range keepAlivePaths {
		if path == p {
			return true
		}
	}
	return false
}

func RegisterSwaggerUI(e *echo.Echo, logger *slog.Logger) {
	e.GET("/test-swagger-init", func(c echo.Context) error {
		return c.JSON(http.StatusOK, echo.Map{"message": "RegisterSwaggerUI was called"})
	})

	wd, err := os.Getwd()
	if err != nil {
		logger.Warn("[routes] RegisterSwaggerUI: failed to get working directory",
			"error", err,
		)
		panic(err)
	}

	docsPath := filepath.Join(wd, "docs")

	serveDocs := func(c echo.Context) error {
		indexPath := filepath.Join(docsPath, "index.html")
		if _, err := os.Stat(indexPath); err != nil {
			logger.Warn("[routes] RegisterSwaggerUI: file not found",
				"path", indexPath,
				"error", err,
			)
			return c.JSON(http.StatusNotFound, echo.Map{"error": "file not found", "path": indexPath})
		}
		return c.File(indexPath)
	}

	e.GET("/docs", serveDocs)
	e.GET("/docs/", serveDocs)
	e.GET("/api-docs", serveDocs)
	e.GET("/api-docs/", serveDocs)

	serveSwaggerSpec := func(c echo.Context) error {
		c.Response().Header().Set(echo.HeaderContentType, "application/x-yaml; charset=UTF-8")
		yamlPath := filepath.Join(docsPath, "swagger.yaml")
		return c.File(yamlPath)
	}

	e.GET("/docs/swagger.yaml", serveSwaggerSpec)
	e.GET("/api-docs/swagger.yaml", serveSwaggerSpec)

}
