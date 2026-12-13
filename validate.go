package main

import (
	"errors"
	"regexp"
	"strings"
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
	ErrInvalidName      = errors.New("name must be 1-100 characters")
	ErrInvalidKey       = errors.New("idempotency key must be at most 255 characters")
	ErrBalanceLimit     = errors.New("transfer would exceed the balance limit")
)

var accountIDPattern = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

func validateAccount(id, name string) error {
	if !accountIDPattern.MatchString(id) {
		return ErrInvalidAccountID
	}
	if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > maxNameLength {
		return ErrInvalidName
	}
	return nil
}
