# Payments Ledger

A small double-entry payments ledger in Go (standard library only).

- **Double-entry:** every transfer writes a debit and a credit in one journal;
  entries always sum to zero. `CheckInvariant` verifies this.
- **Derived balances:** entries are the source of truth; running balances are
  kept in step with them under one lock.
- **Idempotent transfers:** send an `Idempotency-Key` header. A retry with the
  same key returns the original result (`Idempotent-Replayed: true`) and does not
  move money again. Reusing a key with different content returns 422.
- **No overdrafts:** customer accounts cannot go negative. Only the `system`
  funding account can.
- **Payments page:** open `/` to send transfers and watch balances update.

## Run

```bash
go run .            # serves on :8080 (set ADDR to change)
go test -race ./...
go test -run xxx -bench Transfer .
```

## API

| Method | Path | Notes |
|---|---|---|
| POST | `/accounts` | `{"id","name"}` |
| GET | `/accounts`, `/accounts/{id}` | balance in paise (minor units) |
| GET | `/accounts/{id}/entries` | ledger entries for one account |
| POST | `/transfers` | `{"from","to","amount"}` + `Idempotency-Key` header |

## Not yet

- Storage is in memory. A production version would use PostgreSQL with a
  unique constraint on the idempotency key and a transaction per journal.
- Benchmarks measure the ledger core only, not HTTP or the database.
