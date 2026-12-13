# Payments Ledger

A small double-entry payments ledger: a Go HTTP API, PostgreSQL storage and a
web page for sending transfers.

## Guarantees

| Guarantee | How it is enforced |
|---|---|
| A request moves money at most once | Unique `Idempotency-Key` per journal |
| Customer accounts never go negative | Row locks, plus a `CHECK` constraint |
| Every journal sums to zero | Deferred constraint trigger, checked at commit |
| History is never edited | Triggers reject `UPDATE` and `DELETE` |
| Balances match entries | Both are written in the same transaction |

Accounts are locked in id order, so opposite transfers cannot deadlock.
Amounts are integers in paise, capped at 2^53-1.

## Run

With Docker only, this builds the app, starts it with PostgreSQL and serves
http://localhost:8080:

```bash
docker compose up --build
```

For development you also need Go 1.25+.

```bash
make run     # starts PostgreSQL on port 5433 and serves http://localhost:8080
make test    # vet and tests with the race detector
make fuzz    # compares random transfer sequences with a simple reference model
make bench
```

To use your own database, set `DATABASE_URL`. The schema is created on start.
`ADDR` changes the listen address.

## API

POST bodies must be `application/json`.

| Method | Path | Notes |
|---|---|---|
| POST | `/accounts` | `{"id","name"}` |
| GET | `/accounts`, `/accounts/{id}` | balances in paise |
| GET | `/accounts/{id}/entries` | ledger entries for one account |
| POST | `/transfers` | `{"from","to","amount"}` + `Idempotency-Key` header |
| GET | `/healthz` | 503 if the database is unreachable |

A new transfer returns 201. A retry returns 200 with `Idempotent-Replayed: true`
and the original journal. Reusing a key for a different transfer returns 422.
Rejected transfers are not recorded, so the same key can be retried after, for
example, adding funds.

## Layout

```
main.go              configuration and server lifecycle
internal/ledger      types and validation
internal/postgres    storage, migrations, transfer transaction
internal/api         HTTP handlers
web                  payments page
```

## Not yet

- There is no authentication: anyone who can reach the server can move money,
  including from the funding account. Do not expose it publicly.
- Entry and account lists are not paginated.
- Every funding transfer locks the `system` account, so funding is serialised.
