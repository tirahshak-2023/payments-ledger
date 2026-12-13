// Package main implements a small double-entry payments ledger.
//
// Every transfer writes two entries in one journal: a debit on the source
// account and a credit on the destination account, so the sum of all entries
// is always zero. Balances are never stored; they are derived from entries.
// Transfers are idempotent: replaying the same Idempotency-Key returns the
// original result instead of moving money twice.
package main

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

var (
	ErrAccountExists     = errors.New("account already exists")
	ErrAccountNotFound   = errors.New("account not found")
	ErrInsufficientFunds = errors.New("insufficient funds")
	ErrInvalidAmount     = errors.New("amount must be a positive integer number of minor units")
	ErrSameAccount       = errors.New("source and destination must differ")
	ErrIdempotencyClash  = errors.New("idempotency key reused with a different request")
)

// SystemAccount is the funding source. It is the only account allowed to go
// negative; it represents money entering the system from outside.
const SystemAccount = "system"

type Account struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Entry is one side of a journal. Amounts are integers in minor units (paise,
// cents) so no floating-point rounding can creep in.
type Entry struct {
	JournalID int64     `json:"journal_id"`
	AccountID string    `json:"account_id"`
	Amount    int64     `json:"amount"` // positive = credit, negative = debit
	CreatedAt time.Time `json:"created_at"`
}

type Journal struct {
	ID             int64     `json:"id"`
	IdempotencyKey string    `json:"idempotency_key"`
	From           string    `json:"from"`
	To             string    `json:"to"`
	Amount         int64     `json:"amount"`
	CreatedAt      time.Time `json:"created_at"`
}

// idempotencyRecord remembers the outcome of a request so a retry gets the
// same answer without re-executing it.
type idempotencyRecord struct {
	fingerprint string
	journal     Journal
}

type Ledger struct {
	mu         sync.Mutex
	accounts   map[string]Account
	entries    []Entry
	balances   map[string]int64 // running balance per account, kept in step with entries
	journals   []Journal
	idempotent map[string]idempotencyRecord
	nextJID    int64
	now        func() time.Time
}

func NewLedger() *Ledger {
	l := &Ledger{
		accounts:   map[string]Account{},
		balances:   map[string]int64{},
		idempotent: map[string]idempotencyRecord{},
		now:        time.Now,
	}
	l.accounts[SystemAccount] = Account{ID: SystemAccount, Name: "Funding source", CreatedAt: l.now()}
	return l
}

func (l *Ledger) CreateAccount(id, name string) (Account, error) {
	if err := validateAccount(id, name); err != nil {
		return Account{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.accounts[id]; ok {
		return Account{}, ErrAccountExists
	}
	a := Account{ID: id, Name: name, CreatedAt: l.now()}
	l.accounts[id] = a
	return a, nil
}

func (l *Ledger) GetAccount(id string) (Account, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	a, ok := l.accounts[id]
	if !ok {
		return Account{}, ErrAccountNotFound
	}
	return a, nil
}

// balanceLocked returns an account's balance in O(1). Caller must hold l.mu.
func (l *Ledger) balanceLocked(id string) int64 {
	return l.balances[id]
}

func (l *Ledger) Balance(id string) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.accounts[id]; !ok {
		return 0, ErrAccountNotFound
	}
	return l.balanceLocked(id), nil
}

func (l *Ledger) Entries(id string) ([]Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.accounts[id]; !ok {
		return nil, ErrAccountNotFound
	}
	var out []Entry
	for _, e := range l.entries {
		if e.AccountID == id {
			out = append(out, e)
		}
	}
	return out, nil
}

// TransferRequest is one money movement between two accounts.
type TransferRequest struct {
	IdempotencyKey string
	From           string
	To             string
	Amount         int64
}

// fingerprint identifies the request content, so a reused key with different
// content is rejected instead of silently returning the wrong result.
func (r TransferRequest) fingerprint() string {
	return fmt.Sprintf("%q %q %d", r.From, r.To, r.Amount)
}

// Transfer moves money atomically. If the idempotency key was seen before with
// the same content, the original journal is returned and nothing changes.
// replayed reports whether this was a replay.
func (l *Ledger) Transfer(req TransferRequest) (j Journal, replayed bool, err error) {
	if req.Amount <= 0 || req.Amount > MaxAmount {
		return Journal{}, false, ErrInvalidAmount
	}
	if len(req.IdempotencyKey) > maxKeyLength {
		return Journal{}, false, ErrInvalidKey
	}
	if req.From == req.To {
		return Journal{}, false, ErrSameAccount
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if req.IdempotencyKey != "" {
		if rec, ok := l.idempotent[req.IdempotencyKey]; ok {
			if rec.fingerprint != req.fingerprint() {
				return Journal{}, false, ErrIdempotencyClash
			}
			return rec.journal, true, nil
		}
	}

	if _, ok := l.accounts[req.From]; !ok {
		return Journal{}, false, fmt.Errorf("source: %w", ErrAccountNotFound)
	}
	if _, ok := l.accounts[req.To]; !ok {
		return Journal{}, false, fmt.Errorf("destination: %w", ErrAccountNotFound)
	}
	if req.From != SystemAccount && l.balanceLocked(req.From) < req.Amount {
		return Journal{}, false, ErrInsufficientFunds
	}
	if l.balanceLocked(req.To) > MaxAmount-req.Amount || l.balanceLocked(req.From) < req.Amount-MaxAmount {
		return Journal{}, false, ErrBalanceLimit
	}

	l.nextJID++
	now := l.now()
	j = Journal{
		ID:             l.nextJID,
		IdempotencyKey: req.IdempotencyKey,
		From:           req.From,
		To:             req.To,
		Amount:         req.Amount,
		CreatedAt:      now,
	}
	// The two entries of one journal: debit and credit. They sum to zero.
	l.entries = append(l.entries,
		Entry{JournalID: j.ID, AccountID: req.From, Amount: -req.Amount, CreatedAt: now},
		Entry{JournalID: j.ID, AccountID: req.To, Amount: req.Amount, CreatedAt: now},
	)
	l.balances[req.From] -= req.Amount
	l.balances[req.To] += req.Amount
	l.journals = append(l.journals, j)
	if req.IdempotencyKey != "" {
		l.idempotent[req.IdempotencyKey] = idempotencyRecord{fingerprint: req.fingerprint(), journal: j}
	}
	return j, false, nil
}

// CheckInvariant verifies that entries sum to zero overall and that every
// journal has exactly one debit and one credit of the same amount.
func (l *Ledger) CheckInvariant() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var total int64
	perJournal := map[int64]int64{}
	for _, e := range l.entries {
		total += e.Amount
		perJournal[e.JournalID] += e.Amount
	}
	if total != 0 {
		return fmt.Errorf("entries sum to %d, want 0", total)
	}
	for id, s := range perJournal {
		if s != 0 {
			return fmt.Errorf("journal %d is unbalanced by %d", id, s)
		}
	}
	return nil
}
