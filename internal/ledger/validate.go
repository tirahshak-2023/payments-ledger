package ledger

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxAmount bounds both transfers and balances. It is the largest integer a
// JavaScript client can represent exactly, and far enough below the int64
// limit that adding two in-range values cannot overflow.
const MaxAmount int64 = 1<<53 - 1

const (
	maxNameLength = 100
	maxKeyLength  = 255
)

var (
	ErrInvalidAccountID = errors.New("id must be 1-64 characters of a-z, 0-9, _ or -")
	ErrInvalidName      = errors.New("name must be 1-100 printable characters")
	ErrInvalidKey       = errors.New("idempotency key must be 1-255 characters of valid UTF-8")
	ErrInvalidAmount    = errors.New("amount must be a positive integer number of minor units")
	ErrSameAccount      = errors.New("source and destination must differ")
	ErrBalanceLimit     = errors.New("transfer would exceed the balance limit")
)

var accountIDPattern = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// ValidAccountID reports whether id is well formed. No account can exist under
// an id that is not.
func ValidAccountID(id string) bool {
	return accountIDPattern.MatchString(id)
}

// ValidateAccount checks the fields of a new account.
func ValidateAccount(id, name string) error {
	if !ValidAccountID(id) {
		return ErrInvalidAccountID
	}
	if !utf8.ValidString(name) || strings.TrimSpace(name) == "" ||
		utf8.RuneCountInString(name) > maxNameLength || strings.ContainsFunc(name, unicode.IsControl) {
		return ErrInvalidName
	}
	return nil
}

// Validate checks everything about a request that does not depend on stored
// state.
func (r TransferRequest) Validate() error {
	switch {
	case r.IdempotencyKey == "" || len(r.IdempotencyKey) > maxKeyLength || !utf8.ValidString(r.IdempotencyKey):
		return ErrInvalidKey
	case r.Amount <= 0 || r.Amount > MaxAmount:
		return ErrInvalidAmount
	case r.From == r.To:
		return ErrSameAccount
	}
	return nil
}
