package main

import (
	"fmt"
	"testing"
)

// BenchmarkTransfer measures the ledger core (no HTTP) on distinct keys.
func BenchmarkTransfer(b *testing.B) {
	l := NewLedger()
	l.CreateAccount("a", "a")
	l.CreateAccount("b", "b")
	l.Transfer(TransferRequest{IdempotencyKey: "fund", From: SystemAccount, To: "a", Amount: 1 << 40})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, err := l.Transfer(TransferRequest{IdempotencyKey: fmt.Sprint(i), From: "a", To: "b", Amount: 1})
		if err != nil {
			b.Fatal(err)
		}
	}
}
