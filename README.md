# Wallet demo

A small Go wallet service backed by SQLite. Amounts are integer paise. Transfers are atomic, cannot overdraw an account, and accept an optional `Idempotency-Key` header.

## Run

Install Go 1.26 or newer, then run:

```sh
go run ./cmd/wallet -db wallet.db -addr :8080
```

The database file is created automatically. Example requests:

```sh
curl -X POST localhost:8080/accounts
curl -X POST localhost:8080/accounts/ACCOUNT_ID/deposits \
  -H 'Content-Type: application/json' -H 'Idempotency-Key: deposit-1' \
  -d '{"amount_paise":10000}'
curl -X POST localhost:8080/transfers \
  -H 'Content-Type: application/json' -H 'Idempotency-Key: transfer-1' \
  -d '{"from_account_id":"SENDER_ID","to_account_id":"RECEIVER_ID","amount_paise":2500}'
curl localhost:8080/accounts/ACCOUNT_ID
```

Run tests with `go test ./...`. The HTTP API returns JSON errors with an `error` field. Reusing an idempotency key with the same operation returns the original outcome; using it for a different operation returns `409 Conflict`.

## Structure

- `internal/wallet`: domain types, application service, and storage port.
- `internal/sqlite`: SQLite adapter, schema, and transaction implementation.
- `internal/httpapi`: HTTP transport adapter.
- `cmd/wallet`: composition root and process startup.

The application layer owns the rules. The SQLite adapter owns persistence and transactions. The HTTP handler only translates requests and responses. SQLite serializes writes, which is suitable for this demo and its concurrency test, though it limits write throughput.
