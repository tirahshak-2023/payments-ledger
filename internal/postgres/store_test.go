package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"payments-ledger/internal/ledger"
	"payments-ledger/internal/postgres"
	"payments-ledger/internal/postgres/postgrestest"
)

var ctx = context.Background()

func newAccounts(t testing.TB, s *postgres.Store, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if _, err := s.CreateAccount(ctx, id, id); err != nil {
			t.Fatal(err)
		}
	}
}

// newFunded returns a store where asha holds 100000 and ravi nothing.
func newFunded(t testing.TB) *postgres.Store {
	t.Helper()
	s := postgrestest.Open(t)
	newAccounts(t, s, "asha", "ravi")
	mustTransfer(t, s, "fund-asha", ledger.SystemAccount, "asha", 100000)
	return s
}

func req(key, from, to string, amount int64) ledger.TransferRequest {
	return ledger.TransferRequest{IdempotencyKey: key, From: from, To: to, Amount: amount}
}

func mustTransfer(t testing.TB, s *postgres.Store, key, from, to string, amount int64) ledger.Journal {
	t.Helper()
	j, _, err := s.Transfer(ctx, req(key, from, to, amount))
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func assertBalance(t testing.TB, s *postgres.Store, id string, want int64) {
	t.Helper()
	a, err := s.Account(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if a.Balance != want {
		t.Errorf("%s balance=%d, want %d", id, a.Balance, want)
	}
}

func assertBooks(t testing.TB, s *postgres.Store) {
	t.Helper()
	if err := s.CheckInvariant(ctx); err != nil {
		t.Error(err)
	}
}

// concurrently runs n calls at once and returns their results.
func concurrently(n int, call func(i int) (bool, error)) (replayed []bool, errs []error) {
	replayed, errs = make([]bool, n), make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			replayed[i], errs[i] = call(i)
		})
	}
	close(start)
	wg.Wait()
	return replayed, errs
}

func TestTransferWritesBothSides(t *testing.T) {
	s := newFunded(t)
	j := mustTransfer(t, s, "k1", "asha", "ravi", 30000)

	assertBalance(t, s, "asha", 70000)
	assertBalance(t, s, "ravi", 30000)
	entries, err := s.Entries(ctx, "ravi")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].JournalID != j.ID || entries[0].Amount != 30000 {
		t.Errorf("entries=%+v", entries)
	}
	assertBooks(t, s)
}

func TestReplayReturnsOriginalEvenAfterFundsAreGone(t *testing.T) {
	s := newFunded(t)
	first := mustTransfer(t, s, "all", "asha", "ravi", 100000)

	second, replayed, err := s.Transfer(ctx, req("all", "asha", "ravi", 100000))
	if err != nil || !replayed {
		t.Fatalf("replayed=%t err=%v, want a replay", replayed, err)
	}
	if second.ID != first.ID || !second.CreatedAt.Equal(first.CreatedAt) {
		t.Errorf("replay=%+v, want %+v", second, first)
	}
	assertBalance(t, s, "ravi", 100000)
}

func TestReusedKeyWithDifferentContent(t *testing.T) {
	s := newFunded(t)
	mustTransfer(t, s, "same", "asha", "ravi", 100)

	for _, r := range []ledger.TransferRequest{
		req("same", "asha", "ravi", 999),
		req("same", "ravi", "asha", 100),
		req("same", "asha", "nobody", 100),
	} {
		if _, _, err := s.Transfer(ctx, r); !errors.Is(err, ledger.ErrIdempotencyClash) {
			t.Errorf("%+v: err=%v, want ErrIdempotencyClash", r, err)
		}
	}
	assertBalance(t, s, "ravi", 100)
}

func TestRejectedTransfersChangeNothing(t *testing.T) {
	s := newFunded(t)
	cases := []struct {
		req  ledger.TransferRequest
		want error
	}{
		{req("a", "ravi", "asha", 1), ledger.ErrInsufficientFunds},
		{req("b", "ghost", "ravi", 5), ledger.ErrAccountNotFound},
		{req("c", "asha", "ghost", 5), ledger.ErrAccountNotFound},
		{req("d", "asha", "a\x00b", 5), ledger.ErrAccountNotFound},
		{req("e", ledger.SystemAccount, "ravi", ledger.MaxAmount), ledger.ErrBalanceLimit},
	}
	for _, c := range cases {
		if _, _, err := s.Transfer(ctx, c.req); !errors.Is(err, c.want) {
			t.Errorf("%+v: err=%v, want %v", c.req, err, c.want)
		}
	}
	assertBalance(t, s, "asha", 100000)
	assertBalance(t, s, "ravi", 0)
	assertBooks(t, s)
}

func TestRejectedKeyCanBeRetried(t *testing.T) {
	s := newFunded(t)
	r := req("later", "ravi", "asha", 50)
	if _, _, err := s.Transfer(ctx, r); !errors.Is(err, ledger.ErrInsufficientFunds) {
		t.Fatalf("err=%v, want ErrInsufficientFunds", err)
	}
	mustTransfer(t, s, "top-up", "asha", "ravi", 50)
	if _, replayed, err := s.Transfer(ctx, r); err != nil || replayed {
		t.Fatalf("replayed=%t err=%v, want a new transfer", replayed, err)
	}
}

func TestDuplicateAccount(t *testing.T) {
	s := newFunded(t)
	for _, id := range []string{"asha", ledger.SystemAccount} {
		if _, err := s.CreateAccount(ctx, id, "again"); !errors.Is(err, ledger.ErrAccountExists) {
			t.Errorf("%s: err=%v, want ErrAccountExists", id, err)
		}
	}
}

func TestConcurrentTransfersNeverOverdraw(t *testing.T) {
	s := newFunded(t)
	_, errs := concurrently(200, func(i int) (bool, error) {
		_, replayed, err := s.Transfer(ctx, req(fmt.Sprint(i), "asha", "ravi", 1000))
		return replayed, err
	})

	succeeded := 0
	for _, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case !errors.Is(err, ledger.ErrInsufficientFunds):
			t.Fatal(err)
		}
	}
	if succeeded != 100 {
		t.Errorf("succeeded=%d, want 100", succeeded)
	}
	assertBalance(t, s, "asha", 0)
	assertBooks(t, s)
}

func TestConcurrentRetriesMoveMoneyOnce(t *testing.T) {
	s := newFunded(t)
	replayed, errs := concurrently(50, func(int) (bool, error) {
		_, replayed, err := s.Transfer(ctx, req("retry", "asha", "ravi", 700))
		return replayed, err
	})

	fresh := 0
	for i := range errs {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if !replayed[i] {
			fresh++
		}
	}
	if fresh != 1 {
		t.Errorf("%d requests moved money, want 1", fresh)
	}
	assertBalance(t, s, "ravi", 700)
}

// The same key sent for unrelated account pairs never waits on an account lock,
// so only the unique constraint stands between them.
func TestConcurrentKeyClashAcrossAccounts(t *testing.T) {
	s := postgrestest.Open(t)
	const n = 20
	for i := range n {
		newAccounts(t, s, fmt.Sprintf("from-%d", i), fmt.Sprintf("to-%d", i))
		mustTransfer(t, s, fmt.Sprintf("fund-%d", i), ledger.SystemAccount, fmt.Sprintf("from-%d", i), 10)
	}
	// Funding went through the system account; these pairs share nothing.
	_, errs := concurrently(n, func(i int) (bool, error) {
		_, replayed, err := s.Transfer(ctx, req("shared", fmt.Sprintf("from-%d", i), fmt.Sprintf("to-%d", i), 10))
		return replayed, err
	})

	succeeded := 0
	for _, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case !errors.Is(err, ledger.ErrIdempotencyClash):
			t.Error(err)
		}
	}
	if succeeded != 1 {
		t.Errorf("succeeded=%d, want 1", succeeded)
	}
	assertBooks(t, s)
}

func TestOppositeTransfersDoNotDeadlock(t *testing.T) {
	s := newFunded(t)
	mustTransfer(t, s, "fund-ravi", ledger.SystemAccount, "ravi", 100000)

	_, errs := concurrently(200, func(i int) (bool, error) {
		from, to := "asha", "ravi"
		if i%2 == 1 {
			from, to = to, from
		}
		_, replayed, err := s.Transfer(ctx, req(fmt.Sprint(i), from, to, 1))
		return replayed, err
	})
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	assertBooks(t, s)
}

func TestDataAndIdempotencySurviveRestart(t *testing.T) {
	url := postgrestest.URL(t)
	open := func() *postgres.Store {
		s, err := postgres.Open(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	s := open()
	newAccounts(t, s, "asha")
	first := mustTransfer(t, s, "once", ledger.SystemAccount, "asha", 500)
	s.Close()

	s = open()
	defer s.Close()
	again, replayed, err := s.Transfer(ctx, req("once", ledger.SystemAccount, "asha", 500))
	if err != nil || !replayed || again.ID != first.ID {
		t.Fatalf("after restart: id=%d replayed=%t err=%v", again.ID, replayed, err)
	}
	assertBalance(t, s, "asha", 500)
}

func TestInstancesStartingTogetherMigrateOnce(t *testing.T) {
	url := postgrestest.URL(t)
	_, errs := concurrently(8, func(int) (bool, error) {
		s, err := postgres.Open(ctx, url)
		if err == nil {
			s.Close()
		}
		return false, err
	})
	for _, err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}

// The schema must hold even if a bug or a manual query bypasses the Go code.
func TestDatabaseRejectsCorruption(t *testing.T) {
	url := postgrestest.URL(t)
	s, err := postgres.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	newAccounts(t, s, "asha", "ravi")
	mustTransfer(t, s, "fund", ledger.SystemAccount, "asha", 100)

	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	statements := map[string]string{
		"overdraft":         `UPDATE accounts SET balance = -1 WHERE id = 'asha'`,
		"duplicate key":     `INSERT INTO journals (idempotency_key, from_account, to_account, amount) VALUES ('fund', 'asha', 'ravi', 1)`,
		"one-sided journal": `INSERT INTO entries (journal_id, account_id, amount) SELECT id, 'ravi', 5 FROM journals`,
		"edited entry":      `UPDATE entries SET amount = amount * 2`,
		"deleted journal":   `DELETE FROM journals`,
	}
	for name, sql := range statements {
		if _, err := db.Exec(ctx, sql); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	assertBooks(t, s)
}

func BenchmarkTransfer(b *testing.B) {
	s := postgrestest.Open(b)
	const pairs = 64
	for i := range pairs {
		from := fmt.Sprintf("from-%d", i)
		newAccounts(b, s, from, fmt.Sprintf("to-%d", i))
		mustTransfer(b, s, "fund-"+from, ledger.SystemAccount, from, 1<<40)
	}
	var mu sync.Mutex
	n := 0
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			mu.Lock()
			n++
			i := n
			mu.Unlock()
			pair := i % pairs
			if _, _, err := s.Transfer(ctx, req(fmt.Sprint(i), fmt.Sprintf("from-%d", pair), fmt.Sprintf("to-%d", pair), 1)); err != nil {
				b.Error(err)
				return
			}
		}
	})
}
