# Wallet demo

A small HTTP wallet service written in Go and backed by a local SQLite database. It supports creating accounts, depositing money, transferring money, and reading balances.

Amounts are whole paise stored as integers: `10000` paise is ₹100. Transfers happen in one database transaction, so a refused transfer changes neither account. An account cannot be overdrawn.

## Requirements

- Go 1.26 or newer
- No separate database server; SQLite is embedded in the application

The first run downloads the Go modules listed in `go.mod`. Internet access is needed for that initial download.

## Start the service

From the project directory, run:

```powershell
go run ./cmd/wallet -db wallet.db -addr :8080
```

Keep this terminal open while using the service. The database file is created automatically in the current directory and keeps account data across restarts. The `-db` and `-addr` flags can be changed, for example:

```powershell
go run ./cmd/wallet -db demo.db -addr :9090
```

## Try it from a second PowerShell window

Create two accounts. The service generates an ID for each account:

```powershell
$sender = (Invoke-RestMethod -Method Post http://localhost:8080/accounts).id
$receiver = (Invoke-RestMethod -Method Post http://localhost:8080/accounts).id
"Sender: $sender"
"Receiver: $receiver"
```

Deposit 10,000 paise (₹100) into the sender account. The idempotency key is optional; this example includes one so you can retry the same request safely:

```powershell
$depositBody = @{ amount_paise = 10000 } | ConvertTo-Json
Invoke-RestMethod -Method Post `
  -Uri "http://localhost:8080/accounts/$sender/deposits" `
  -Headers @{ "Idempotency-Key" = "deposit-$sender-1" } `
  -ContentType "application/json" -Body $depositBody
```

Transfer 2,500 paise (₹25) to the receiver:

```powershell
$transferBody = @{
  from_account_id = $sender
  to_account_id = $receiver
  amount_paise = 2500
} | ConvertTo-Json

Invoke-RestMethod -Method Post `
  -Uri "http://localhost:8080/transfers" `
  -Headers @{ "Idempotency-Key" = "transfer-demo-1" } `
  -ContentType "application/json" -Body $transferBody
```

Read either balance:

```powershell
Invoke-RestMethod "http://localhost:8080/accounts/$sender"
Invoke-RestMethod "http://localhost:8080/accounts/$receiver"
```

The expected balances are `7500` paise for the sender and `2500` paise for the receiver. Try transferring more than the sender has; the service returns an error and leaves both balances unchanged.

## API at a glance

| Method and path | Purpose | Request body |
| --- | --- | --- |
| `POST /accounts` | Create an empty account | None |
| `GET /accounts/{id}` | Read an account and its balance | None |
| `POST /accounts/{id}/deposits` | Add funds | `{"amount_paise": 10000}` |
| `POST /transfers` | Move funds between accounts | `{"from_account_id":"…","to_account_id":"…","amount_paise":2500}` |

Requests with a body use `Content-Type: application/json`. Deposit and transfer requests may include an `Idempotency-Key` header. Repeating the same key with the same request returns the original response without applying the operation again. This includes the original balance returned by a deposit, even if the account balance has changed since. Reusing a key for a different request returns `409 Conflict`. If the key is omitted, the request is treated as new each time.

The service returns JSON. Errors have the form `{"error":"…"}`; an unknown account returns `404`, while an insufficient-funds or invalid-amount request returns `409`.

## How the code is organized

An HTTP request follows this path:

1. `internal/httpapi` parses the request and writes the response.
2. `internal/wallet` applies the account and money-movement rules through a small storage interface.
3. `internal/sqlite` implements that interface and commits each deposit or transfer together with its ledger record and, when supplied, its idempotency record.
4. `cmd/wallet` connects the pieces and starts the HTTP server.

This keeps request handling, wallet rules, and database details in separate packages. SQLite serializes writes, which keeps concurrent transfers safe for this demo, though it limits write throughput compared with a server database.

## Tests

Run the full test suite from the project directory:

```powershell
go test ./...
```

The tests cover a successful transfer, a refused transfer with unchanged balances, duplicate requests and retries after restart, migration of an older database schema, and concurrent transfers conserving the total balance.
