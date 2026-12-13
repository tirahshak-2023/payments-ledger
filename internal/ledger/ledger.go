// Package ledger defines the domain of a double-entry payments ledger.
//
// Every transfer writes one journal with two entries, a debit and a credit, so
// all entries always sum to zero. Amounts are integers in minor units (paise),
// which rules out floating-point rounding.
package ledger

import (
	"errors"
	"time"
)

// SystemAccount is the funding source. It is the only account allowed to go
// negative; it represents money entering the system from outside.
const SystemAccount = "system"

var (
	ErrAccountExists     = errors.New("account already exists")
	ErrAccountNotFound   = errors.New("account not found")
	ErrInsufficientFunds = errors.New("insufficient funds")
	ErrIdempotencyClash  = errors.New("idempotency key reused with a different request")
)

// Account holds a running balance that is updated in the same transaction as
// the entries it summarises.
type Account struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Balance   int64     `json:"balance"`
	CreatedAt time.Time `json:"created_at"`
}

// Entry is one side of a journal.
type Entry struct {
	JournalID int64     `json:"journal_id"`
	AccountID string    `json:"account_id"`
	Amount    int64     `json:"amount"` // positive = credit, negative = debit
	CreatedAt time.Time `json:"created_at"`
}

// Journal records one completed transfer.
type Journal struct {
	ID             int64     `json:"id"`
	IdempotencyKey string    `json:"idempotency_key"`
	From           string    `json:"from"`
	To             string    `json:"to"`
	Amount         int64     `json:"amount"`
	CreatedAt      time.Time `json:"created_at"`
}

// TransferRequest is one money movement between two accounts.
type TransferRequest struct {
	IdempotencyKey string
	From           string
	To             string
	Amount         int64
}

// Matches reports whether j is the result of this same request.
func (r TransferRequest) Matches(j Journal) bool {
	return r.From == j.From && r.To == j.To && r.Amount == j.Amount
}
