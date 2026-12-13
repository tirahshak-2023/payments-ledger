package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBalanceCannotOverflow(t *testing.T) {
	l := NewLedger()
	if _, err := l.CreateAccount("ravi", "Ravi"); err != nil {
		t.Fatal(err)
	}
	_, _, err := l.Transfer(TransferRequest{IdempotencyKey: "max", From: SystemAccount, To: "ravi", Amount: MaxAmount})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = l.Transfer(TransferRequest{IdempotencyKey: "over", From: SystemAccount, To: "ravi", Amount: 1})
	if !errors.Is(err, ErrBalanceLimit) {
		t.Fatalf("err=%v, want ErrBalanceLimit", err)
	}
}

func TestFingerprintSeparatesFields(t *testing.T) {
	a := TransferRequest{From: "a|b", To: "c", Amount: 1}
	b := TransferRequest{From: "a", To: "b|c", Amount: 1}
	if a.fingerprint() == b.fingerprint() {
		t.Fatalf("different requests share fingerprint %q", a.fingerprint())
	}
}

func TestRejectedRequestBodies(t *testing.T) {
	cases := []struct {
		name, contentType, body string
		status                  int
	}{
		{"form post from another site", "text/plain", `{"id":"eve","name":"Eve"}`, http.StatusUnsupportedMediaType},
		{"trailing data", "application/json", `{"id":"eve","name":"Eve"} x`, http.StatusBadRequest},
		{"markup in id", "application/json", `{"id":"<img src=x>","name":"Eve"}`, http.StatusBadRequest},
		{"blank name", "application/json", `{"id":"eve","name":"  "}`, http.StatusBadRequest},
		{"long name", "application/json", `{"id":"eve","name":"` + strings.Repeat("e", 101) + `"}`, http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/accounts", strings.NewReader(c.body))
			req.Header.Set("Content-Type", c.contentType)
			rec := httptest.NewRecorder()
			NewServer(NewLedger()).ServeHTTP(rec, req)
			if rec.Code != c.status {
				t.Fatalf("status %d, want %d: %s", rec.Code, c.status, rec.Body)
			}
		})
	}
}
