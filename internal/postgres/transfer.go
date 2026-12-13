package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"payments-ledger/internal/ledger"
)

// Transfer moves money atomically. If the idempotency key has already been used
// for the same request, the original journal is returned with replayed set and
// nothing changes. Rejected requests are not recorded, so their key can be
// retried once the cause is fixed.
func (s *Store) Transfer(ctx context.Context, req ledger.TransferRequest) (j ledger.Journal, replayed bool, err error) {
	if err := req.Validate(); err != nil {
		return ledger.Journal{}, false, err
	}
	// Read committed is enough because both account rows are locked before
	// their balances are used.
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		j, replayed, err = transfer(ctx, tx, req)
		return err
	})
	if err != nil {
		return ledger.Journal{}, false, err
	}
	return j, replayed, nil
}

func transfer(ctx context.Context, tx pgx.Tx, req ledger.TransferRequest) (ledger.Journal, bool, error) {
	var none ledger.Journal

	balances, err := lockAccounts(ctx, tx, req.From, req.To)
	if err != nil {
		return none, false, err
	}

	// Look for a replay before checking funds: a retry must succeed even if the
	// original transfer emptied the source account.
	prior, found, err := journalByKey(ctx, tx, req.IdempotencyKey)
	if err != nil {
		return none, false, err
	}
	if found {
		return replay(req, prior)
	}

	from, ok := balances[req.From]
	if !ok {
		return none, false, fmt.Errorf("source: %w", ledger.ErrAccountNotFound)
	}
	to, ok := balances[req.To]
	if !ok {
		return none, false, fmt.Errorf("destination: %w", ledger.ErrAccountNotFound)
	}
	if req.From != ledger.SystemAccount && from < req.Amount {
		return none, false, ledger.ErrInsufficientFunds
	}
	if to > ledger.MaxAmount-req.Amount || from < req.Amount-ledger.MaxAmount {
		return none, false, ledger.ErrBalanceLimit
	}

	j := ledger.Journal{IdempotencyKey: req.IdempotencyKey, From: req.From, To: req.To, Amount: req.Amount}
	err = tx.QueryRow(ctx, `
		INSERT INTO journals (idempotency_key, from_account, to_account, amount)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (idempotency_key) DO NOTHING
		RETURNING id, created_at`,
		j.IdempotencyKey, j.From, j.To, j.Amount).Scan(&j.ID, &j.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		// A request for different accounts took the key while we were working.
		prior, found, err := journalByKey(ctx, tx, req.IdempotencyKey)
		if err != nil || !found {
			return none, false, fmt.Errorf("read conflicting journal: found=%t: %w", found, err)
		}
		return replay(req, prior)
	}
	if err != nil {
		return none, false, fmt.Errorf("insert journal: %w", err)
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO entries (journal_id, account_id, amount) VALUES ($1, $2, $3), ($1, $4, $5)`,
		j.ID, j.From, -j.Amount, j.To, j.Amount); err != nil {
		return none, false, fmt.Errorf("insert entries: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE accounts SET balance = balance + CASE id WHEN $1 THEN -$3::bigint ELSE $3::bigint END
		 WHERE id IN ($1, $2)`,
		j.From, j.To, j.Amount); err != nil {
		return none, false, fmt.Errorf("update balances: %w", err)
	}
	return j, false, nil
}

// lockAccounts locks the rows in id order, so that opposite transfers between
// the same two accounts cannot deadlock. Unknown ids are absent from the result.
func lockAccounts(ctx context.Context, tx pgx.Tx, ids ...string) (map[string]int64, error) {
	valid := make([]string, 0, len(ids))
	for _, id := range ids {
		if ledger.ValidAccountID(id) {
			valid = append(valid, id)
		}
	}
	rows, err := tx.Query(ctx,
		`SELECT id, balance FROM accounts WHERE id = ANY($1) ORDER BY id FOR NO KEY UPDATE`, valid)
	if err != nil {
		return nil, fmt.Errorf("lock accounts: %w", err)
	}
	balances := make(map[string]int64, len(valid))
	var id string
	var balance int64
	_, err = pgx.ForEachRow(rows, []any{&id, &balance}, func() error {
		balances[id] = balance
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("lock accounts: %w", err)
	}
	return balances, nil
}

func journalByKey(ctx context.Context, tx pgx.Tx, key string) (ledger.Journal, bool, error) {
	var j ledger.Journal
	err := tx.QueryRow(ctx, `
		SELECT id, idempotency_key, from_account, to_account, amount, created_at
		FROM journals WHERE idempotency_key = $1`,
		key).Scan(&j.ID, &j.IdempotencyKey, &j.From, &j.To, &j.Amount, &j.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ledger.Journal{}, false, nil
	}
	if err != nil {
		return ledger.Journal{}, false, fmt.Errorf("look up idempotency key: %w", err)
	}
	return j, true, nil
}

func replay(req ledger.TransferRequest, prior ledger.Journal) (ledger.Journal, bool, error) {
	if !req.Matches(prior) {
		return ledger.Journal{}, false, ledger.ErrIdempotencyClash
	}
	return prior, true, nil
}
