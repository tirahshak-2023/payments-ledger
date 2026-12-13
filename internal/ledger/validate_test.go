package ledger

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateAccount(t *testing.T) {
	cases := []struct {
		desc, id, name string
		want           error
	}{
		{"ok", "asha_01", "Asha Rao", nil},
		{"unicode name", "asha", "आशा", nil},
		{"empty id", "", "x", ErrInvalidAccountID},
		{"markup id", "<img>", "x", ErrInvalidAccountID},
		{"long id", strings.Repeat("a", 65), "x", ErrInvalidAccountID},
		{"blank name", "asha", "  ", ErrInvalidName},
		{"long name", "asha", strings.Repeat("a", 101), ErrInvalidName},
		{"nul in name", "asha", "a\x00b", ErrInvalidName},
		{"invalid utf-8", "asha", "a\xffb", ErrInvalidName},
	}
	for _, c := range cases {
		if err := ValidateAccount(c.id, c.name); !errors.Is(err, c.want) {
			t.Errorf("%s: err=%v, want %v", c.desc, err, c.want)
		}
	}
}

func TestValidateTransfer(t *testing.T) {
	ok := TransferRequest{IdempotencyKey: "k", From: "a", To: "b", Amount: 1}
	cases := []struct {
		desc   string
		change func(*TransferRequest)
		want   error
	}{
		{"ok", func(*TransferRequest) {}, nil},
		{"largest amount", func(r *TransferRequest) { r.Amount = MaxAmount }, nil},
		{"no key", func(r *TransferRequest) { r.IdempotencyKey = "" }, ErrInvalidKey},
		{"long key", func(r *TransferRequest) { r.IdempotencyKey = strings.Repeat("k", 256) }, ErrInvalidKey},
		{"invalid utf-8 key", func(r *TransferRequest) { r.IdempotencyKey = "\xff" }, ErrInvalidKey},
		{"zero", func(r *TransferRequest) { r.Amount = 0 }, ErrInvalidAmount},
		{"negative", func(r *TransferRequest) { r.Amount = -5 }, ErrInvalidAmount},
		{"too large", func(r *TransferRequest) { r.Amount = MaxAmount + 1 }, ErrInvalidAmount},
		{"same account", func(r *TransferRequest) { r.To = r.From }, ErrSameAccount},
	}
	for _, c := range cases {
		r := ok
		c.change(&r)
		if err := r.Validate(); !errors.Is(err, c.want) {
			t.Errorf("%s: err=%v, want %v", c.desc, err, c.want)
		}
	}
}
