package postgres_test

import (
	"errors"
	"fmt"
	"math/big"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"payments-ledger/internal/ledger"
	"payments-ledger/internal/postgres"
	"payments-ledger/internal/postgres/postgrestest"
)

// model is a deliberately naive ledger to compare the real one against. It uses
// big integers so it cannot share an overflow bug.
type model struct {
	balances map[string]*big.Int
	used     map[string]ledger.TransferRequest
}

func (m *model) transfer(r ledger.TransferRequest) (replayed bool, err error) {
	if r.Amount <= 0 || r.Amount > ledger.MaxAmount {
		return false, ledger.ErrInvalidAmount
	}
	if r.From == r.To {
		return false, ledger.ErrSameAccount
	}
	if prior, ok := m.used[r.IdempotencyKey]; ok {
		if prior != r {
			return false, ledger.ErrIdempotencyClash
		}
		return true, nil
	}
	from, to := m.balances[r.From], m.balances[r.To]
	if from == nil || to == nil {
		return false, ledger.ErrAccountNotFound
	}
	amount, limit := big.NewInt(r.Amount), big.NewInt(ledger.MaxAmount)
	newFrom, newTo := new(big.Int).Sub(from, amount), new(big.Int).Add(to, amount)
	if r.From != ledger.SystemAccount && newFrom.Sign() < 0 {
		return false, ledger.ErrInsufficientFunds
	}
	if newFrom.CmpAbs(limit) > 0 || newTo.CmpAbs(limit) > 0 {
		return false, ledger.ErrBalanceLimit
	}
	m.balances[r.From], m.balances[r.To] = newFrom, newTo
	m.used[r.IdempotencyKey] = r
	return false, nil
}

// FuzzTransfers reads each four bytes as one transfer. The small pools of keys
// and accounts make replays, clashes and overdrafts common.
func FuzzTransfers(f *testing.F) {
	f.Add([]byte{0, 0x01, 3, 1, 0, 0x01, 3, 1, 0, 0x01, 4, 1}) // replay, then clash
	f.Add([]byte{0, 0x12, 5, 1, 1, 0x23, 5, 9})                // overdraft
	f.Add([]byte{0, 0x01, 6, 1, 1, 0x02, 6, 1, 2, 0x01, 1, 1}) // balance limit
	f.Add([]byte{0, 0x14, 1, 1, 1, 0x11, 1, 1, 2, 0x01, 0, 1}) // unknown, same, zero

	url := postgrestest.URL(f)
	s, err := postgres.Open(ctx, url)
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(s.Close)
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(db.Close)

	ids := []string{ledger.SystemAccount, "a", "b", "c", "ghost"}
	amounts := []int64{0, 1, 7, 100, -1, 5000, ledger.MaxAmount, ledger.MaxAmount + 1}

	f.Fuzz(func(t *testing.T, ops []byte) {
		if _, err := db.Exec(ctx, `TRUNCATE entries, journals; DELETE FROM accounts WHERE id <> 'system'; UPDATE accounts SET balance = 0`); err != nil {
			t.Fatal(err)
		}
		newAccounts(t, s, "a", "b", "c")
		m := &model{balances: map[string]*big.Int{}, used: map[string]ledger.TransferRequest{}}
		for _, id := range ids[:4] {
			m.balances[id] = new(big.Int)
		}

		for i := 0; i+3 < len(ops) && i < 200; i += 4 {
			r := req(
				fmt.Sprint(ops[i]%8),
				ids[int(ops[i+1]>>4)%len(ids)],
				ids[int(ops[i+1]&0xf)%len(ids)],
				amounts[int(ops[i+2])%len(amounts)],
			)
			wantReplay, wantErr := m.transfer(r)
			_, replayed, err := s.Transfer(ctx, r)
			if !errors.Is(err, wantErr) || replayed != wantReplay {
				t.Fatalf("step %d %+v: replayed=%t err=%v, model says replayed=%t err=%v", i/4, r, replayed, err, wantReplay, wantErr)
			}
		}

		for id, want := range m.balances {
			assertBalance(t, s, id, want.Int64())
		}
		assertBooks(t, s)
	})
}
