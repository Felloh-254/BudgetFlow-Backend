# BudgetFlow Backend

BudgetFlow is a Go REST API for personal finance management. It gives users a single place to manage budgets, accounts, categories, and transactions, then exposes a summary of their financial activity.

The API uses Echo for HTTP routing, PostgreSQL for persistence, and JWT bearer tokens for authentication.

## What It Does

- Register users and log in with email and password.
- Create and manage budgets and accounts.
- Record income, expenses, and transfers between accounts.
- Keep account balances consistent with transaction ledger entries.
- Read a financial summary for the authenticated user.
- Explore the API through the bundled Swagger UI and OpenAPI specification.

## Requirements

- Go 1.22 or newer
- PostgreSQL
- The `migrate` CLI for applying database migrations

## Quick Start

1. Clone the repository and enter the project directory.
2. Create a `.env` file in the project root:

```dotenv
PORT=8080
DATABASE_URL=postgres://user:password@localhost:5432/budgetflow?sslmode=disable
JWT_SECRET=replace-with-a-long-random-secret
JWT_EXPIRY_HOURS=24
CORS_ORIGIN=http://localhost:5173,https://localhost
LOG_LEVEL=info
LOG_FORMAT=text
# Optional: enables POST /api/auth/google
GOOGLE_CLIENT_ID=your-client-id.apps.googleusercontent.com
```

`PORT`, `DATABASE_URL`, `JWT_SECRET`, `JWT_EXPIRY_HOURS`, `CORS_ORIGIN`, `LOG_LEVEL` and `LOG_FORMAT` are required; the server refuses to start without them. `CORS_ORIGIN` is a comma-separated list of allowed browser origins (`*` allows any). The Android app's WebView origin (`https://localhost`) is always allowed, so you don't need to add it. `GOOGLE_CLIENT_ID` must be the same OAuth client id the frontend uses as `VITE_GOOGLE_CLIENT_ID`. URL-encode special characters in database usernames and passwords.

3. Create the PostgreSQL database named in `DATABASE_URL`.
4. Apply the schema:

```bash
make migrate-up
```

5. Start the API:

```bash
make run
```

The server starts on `http://localhost:8080` by default.

## Verify the Server

```bash
curl http://localhost:8080/healthz
```

Expected response:

```json
{"status":"ok"}
```

Interactive documentation is available at [http://localhost:8080/docs](http://localhost:8080/docs). The source specification is in [openapi.yaml](openapi.yaml), and the documentation details are in [API_DOCUMENTATION.md](API_DOCUMENTATION.md).

## Authentication

Register or log in first:

```bash
curl -X POST http://localhost:8080/api/auth/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"user@example.com","password":"password123","name":"Example User"}'
```

Both registration and login return a JWT in the `token` field. Send it with protected requests:

```bash
curl http://localhost:8080/api/me \
  -H 'Authorization: Bearer YOUR_TOKEN'
```

## API Overview

Public endpoints:

- `POST /api/auth/register` - create an account
- `POST /api/auth/login` - receive a JWT
- `POST /api/auth/google` - sign in with a Google ID token
- `POST /api/forgot-password` - request a password reset (email delivery not implemented yet)

Protected endpoints require `Authorization: Bearer <token>`:

- `GET /api/me` - current user
- `GET|POST|PUT|DELETE /api/budgets` - budget management
- `GET|POST|PUT|DELETE /api/accounts` - account management
- `GET /api/transactions` - list transactions
- `POST /api/transactions/income` - record income
- `POST /api/transactions/expense` - record an expense
- `POST /api/transactions/transfer` - transfer money between accounts
- `POST /api/transactions/account-movement` - record one side of a statement transfer on one account
- `DELETE /api/transactions/:id` - delete a transaction and reverse its ledger effects
- `GET /api/summary` - financial summary
- `POST /api/mpesa/messages` - ingest a batch of M-Pesa SMS
- `POST /api/mpesa/statements` - import a Safaricom M-Pesa statement PDF
- `GET /api/mpesa/pending`, `POST /api/mpesa/pending/:id/approve`, `DELETE /api/mpesa/pending/:id` - review inbox
- `GET|POST /api/mpesa/rules`, `DELETE /api/mpesa/rules/:id` - remembered payee rules
- `GET|PUT /api/mpesa/settings` - review-everything switch
- `POST /api/mpesa/accounts/:id/adjust` - match an account to its latest SMS balance
- `GET|POST /api/devices`, `DELETE /api/devices/:id` - connect or disconnect a phone for background sync
- `GET|POST /api/fundraisers`, `GET|PUT|DELETE /api/fundraisers/:id` - fundraisers (harambee)
- `/api/fundraisers/:id/members|pledges|contributions|expenses` and `/move-transaction` - see the OpenAPI spec

Device-token endpoints (`Authorization: Device <token>`), used by the Android app:

- `GET /api/device/ping` - check that a phone's token still works
- `POST /api/device/mpesa/messages` - the same as `/api/mpesa/messages`, posting to the phone's M-Pesa account

Transaction creation is intentionally split by type. Amounts are supplied as positive values; the API determines the ledger direction from the transaction type. A quick entry only needs `amount`, `account_id`, and `type`; the API defaults the title, category, and date when they are omitted. Notes and fees are optional. Transfers use `from_account_id` and `to_account_id` instead of `account_id`.

The `Idempotency-Key` header is optional. Clients that may retry a request should provide one; the backend safely accepts simple form submissions without making users manage request identifiers.

## M-Pesa SMS Sync

The phone forwards SMS from the `MPESA` sender to `POST /api/mpesa/messages`. The backend parses them (`internal/mpesa`), records them through the same ledger path as manual entries, and discards the text. Nothing from other senders is processed, and raw message text is never stored or logged.

- **No duplicates.** The M-Pesa transaction code is the idempotency key (`mpesa:<CODE>`). SMS capture, inbox backfill, PDF statement imports and Daraja callbacks all use it, so the same transaction is only recorded once.
- **PDF statement import.** Send a `multipart/form-data` request to `POST /api/mpesa/statements` with `file` (text-based PDF), optional `pin`, and optional `account_id`. The PDF and PIN are processed in memory and are not persisted. Completed rows are imported oldest first; other statement rows are reported in `skipped_rows`. Paid-in/withdrawn values drive the transaction amount, and transaction types are inferred from the Details column; a separate fee is not inferred because the statement columns do not provide one.
- **Independent statement balances.** Each statement updates only the account selected for that import. An Equity CSV row transferring money to the user's own M-Pesa line is recorded as a transfer movement on Equity; the Safaricom statement records the M-Pesa credit separately. Their balances can be imported and reconciled independently without linking the rows. Transfers do not inflate income or expense totals.
- **Bank-originated M-Pesa credits.** A Safaricom row labelled as a bank credit goes to review because the label cannot prove the source account is yours. You can record it as income, link it to another account, or record an unlinked transfer credit on M-Pesa. The last choice can be remembered for future rows from that counterparty, while money received from other KCB or Equity users remains income unless you choose otherwise.
- **Mapping.** Received money and deposits become income. Sent money, Paybill, Buy Goods, Pochi la Biashara, withdrawals and airtime become expenses with the fee as `transaction_cost`. M-Shwari moves and known digital lenders (Tala, Branch, KCB M-Pesa, Hustler Fund and others) become transfers against savings or loan accounts. Fuliza debt is held as an internal liability attached to the specific M-Pesa line and shown on that account, not as a separate user account. Reversals undo the original transaction.
- **Review inbox.** New payees can be sent for review (`review_all`), and saved rules ("always treat this Paybill account as Rent") apply automatically afterwards. Only the parsed fields of pending items are stored, and they are deleted once handled.
- **Out-of-order messages.** A message that would take the app balance below zero waits and is retried after each batch, so a backfill that arrives out of order still settles.
- **Background sync from a phone.** `POST /api/devices` issues a per-phone token. It is shown once and stored only as a SHA-256 hash, can only submit M-Pesa messages, and stays valid until revoked. JWTs expire, so they would stop background sync; device tokens don't.
- **Balance drift.** The balance printed in each SMS is kept, latest value only, as `reported_balance` on the account. The difference from the app balance shows when something was missed, and `/adjust` corrects it.

## Fundraisers (harambee)

Organizers collect into their **own** M-Pesa, Pochi, Till, Paybill or bank. The app never holds or moves money; it records it.

- **Separate books.** Each fundraiser has its own ledger account (`accounts.type = 'fundraiser'`). Every contribution and expense is a normal ledger transaction tagged with `fundraiser_id`, so personal summaries, budgets, account lists and transaction lists leave it out.
- **Roles.** The organizer (creator) manages everything. Treasurers, added by email, record pledges, contributions and expenses.
- **Pledges and matching.** Each pledge gets a reference `CODE-N`, which contributors can type as the Paybill account number. A contribution is matched to a pledge by that reference first, then by phone number (including Safaricom's masked `0712***678` form). Organizers can match by hand. Pledges show as paid, partly paid or not yet paid.
- **SMS fallback.** When collections land in the organizer's own M-Pesa (`held_in_account_id`), incoming SMS from pledgers' phones (`sms_capture = pledgers`), or all incoming money on a dedicated line (`all`), are recorded as contributions instead of personal income. Anything else can be chosen in the M-Pesa inbox or moved in later with `/move-transaction`. Money held this way is reported as `held_balance` on the personal account, so balance-drift checks still match the SMS.
- **No double counting.** M-Pesa codes remain the idempotency key across personal sync, fundraisers and (later) Daraja.

## Project Structure

```text
cmd/api/              Application entry point and dependency wiring
internal/config/      Environment configuration
internal/routes/      Public and protected route registration
internal/handler/     HTTP request and response handling
internal/service/     Business rules
internal/repository/  PostgreSQL data access and ledger operations
internal/models/      API and database models
internal/mpesa/       M-Pesa SMS parser and known lenders (pure, unit tested)
migrations/           Versioned PostgreSQL schema changes
docs/                 Swagger UI assets
openapi.yaml          OpenAPI 3 specification
```

The application follows a straightforward flow: routes call handlers, handlers call services, and services use repositories. Transaction writes update the transaction, ledger entries, and cached account balances together.

## Useful Commands

```bash
make run            # start the API
make build          # build bin/api
make migrate-up    # apply all pending migrations
make migrate-down  # roll back the latest migration
make tidy           # normalize Go dependencies
go test ./...       # parser, planner and auth tests
```

## Database Migrations

Each migration has an `.up.sql` file and a matching `.down.sql` file. Migrations are numbered and should be applied in order. The current schema includes users, categories, budgets, accounts, transactions, ledger entries, and account balance caching.

## Related Documentation

- [API documentation guide](API_DOCUMENTATION.md)
- [Architecture refactor notes](ARCHITECTURE_REFACTOR.md)
- [OpenAPI specification](openapi.yaml)
