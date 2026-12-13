// Package postgres stores the ledger in PostgreSQL.
package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"payments-ledger/internal/ledger"
)

const uniqueViolation = "23505"

// Store is safe for concurrent use, including by several processes sharing one
// database.
type Store struct {
	pool *pgxpool.Pool
}

// Open connects to the database and brings its schema up to date.
func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	s := &Store{pool: pool}
	if err := s.migrate(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

func (s *Store) CreateAccount(ctx context.Context, id, name string) (ledger.Account, error) {
	if err := ledger.ValidateAccount(id, name); err != nil {
		return ledger.Account{}, err
	}
	a := ledger.Account{ID: id, Name: name}
	err := s.pool.QueryRow(ctx,
		`INSERT INTO accounts (id, name) VALUES ($1, $2) RETURNING created_at`,
		id, name).Scan(&a.CreatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return ledger.Account{}, ledger.ErrAccountExists
	}
	if err != nil {
		return ledger.Account{}, fmt.Errorf("create account: %w", err)
	}
	return a, nil
}

func (s *Store) Account(ctx context.Context, id string) (ledger.Account, error) {
	if !ledger.ValidAccountID(id) {
		return ledger.Account{}, ledger.ErrAccountNotFound
	}
	var a ledger.Account
	err := s.pool.QueryRow(ctx,
		`SELECT id, name, balance, created_at FROM accounts WHERE id = $1`,
		id).Scan(&a.ID, &a.Name, &a.Balance, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ledger.Account{}, ledger.ErrAccountNotFound
	}
	if err != nil {
		return ledger.Account{}, fmt.Errorf("get account: %w", err)
	}
	return a, nil
}

// Accounts returns every account ordered by id.
func (s *Store) Accounts(ctx context.Context) ([]ledger.Account, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, balance, created_at FROM accounts ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ledger.Account])
}

// Entries returns an account's entries, oldest first.
func (s *Store) Entries(ctx context.Context, id string) ([]ledger.Entry, error) {
	if _, err := s.Account(ctx, id); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT journal_id, account_id, amount, created_at FROM entries WHERE account_id = $1 ORDER BY id`, id)
	if err != nil {
		return nil, fmt.Errorf("list entries: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ledger.Entry])
}

// CheckInvariant verifies that every journal sums to zero and that every stored
// balance equals the sum of that account's entries.
func (s *Store) CheckInvariant(ctx context.Context) error {
	var unbalanced, drifted int
	err := s.pool.QueryRow(ctx, `
		SELECT
			(SELECT count(*) FROM (
				SELECT journal_id FROM entries GROUP BY journal_id HAVING sum(amount) <> 0
			) j),
			(SELECT count(*) FROM accounts a
			 WHERE a.balance <> (SELECT coalesce(sum(amount), 0) FROM entries e WHERE e.account_id = a.id))
	`).Scan(&unbalanced, &drifted)
	if err != nil {
		return fmt.Errorf("check invariant: %w", err)
	}
	if unbalanced != 0 || drifted != 0 {
		return fmt.Errorf("%d unbalanced journals, %d balances out of step with entries", unbalanced, drifted)
	}
	return nil
}
