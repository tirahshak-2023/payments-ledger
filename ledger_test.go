package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func newFunded(t *testing.T) *Ledger {
	t.Helper()
	l := NewLedger()
	for _, id := range []string{"asha", "ravi"} {
		if _, err := l.CreateAccount(id, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := l.Transfer(TransferRequest{IdempotencyKey: "fund-asha", From: SystemAccount, To: "asha", Amount: 100000}); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestTransferMovesMoneyAndKeepsBooksBalanced(t *testing.T) {
	l := newFunded(t)
	if _, _, err := l.Transfer(TransferRequest{IdempotencyKey: "k1", From: "asha", To: "ravi", Amount: 30000}); err != nil {
		t.Fatal(err)
	}
	asha, _ := l.Balance("asha")
	ravi, _ := l.Balance("ravi")
	if asha != 70000 || ravi != 30000 {
		t.Fatalf("balances asha=%d ravi=%d, want 70000 and 30000", asha, ravi)
	}
	if err := l.CheckInvariant(); err != nil {
		t.Fatal(err)
	}
}

func TestReplayedKeyDoesNotMoveMoneyTwice(t *testing.T) {
	l := newFunded(t)
	req := TransferRequest{IdempotencyKey: "retry-me", From: "asha", To: "ravi", Amount: 20000}
	first, replayed1, err := l.Transfer(req)
	if err != nil || replayed1 {
		t.Fatalf("first call: err=%v replayed=%v", err, replayed1)
	}
	second, replayed2, err := l.Transfer(req)
	if err != nil || !replayed2 {
		t.Fatalf("second call: err=%v replayed=%v, want replay", err, replayed2)
	}
	if first.ID != second.ID {
		t.Fatalf("replay returned journal %d, want original %d", second.ID, first.ID)
	}
	if ravi, _ := l.Balance("ravi"); ravi != 20000 {
		t.Fatalf("ravi=%d after retry, want 20000 (charged once)", ravi)
	}
}

func TestReusedKeyWithDifferentContentIsRejected(t *testing.T) {
	l := newFunded(t)
	if _, _, err := l.Transfer(TransferRequest{IdempotencyKey: "same", From: "asha", To: "ravi", Amount: 100}); err != nil {
		t.Fatal(err)
	}
	_, _, err := l.Transfer(TransferRequest{IdempotencyKey: "same", From: "asha", To: "ravi", Amount: 999})
	if !errors.Is(err, ErrIdempotencyClash) {
		t.Fatalf("err=%v, want ErrIdempotencyClash", err)
	}
}

func TestOverdraftRejectedForCustomerAccounts(t *testing.T) {
	l := newFunded(t)
	_, _, err := l.Transfer(TransferRequest{IdempotencyKey: "big", From: "ravi", To: "asha", Amount: 1})
	if !errors.Is(err, ErrInsufficientFunds) {
		t.Fatalf("err=%v, want ErrInsufficientFunds", err)
	}
	if err := l.CheckInvariant(); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidRequests(t *testing.T) {
	l := newFunded(t)
	cases := map[string]struct {
		req  TransferRequest
		want error
	}{
		"zero amount":    {TransferRequest{From: "asha", To: "ravi", Amount: 0}, ErrInvalidAmount},
		"negative":       {TransferRequest{From: "asha", To: "ravi", Amount: -5}, ErrInvalidAmount},
		"same account":   {TransferRequest{From: "asha", To: "asha", Amount: 5}, ErrSameAccount},
		"unknown source": {TransferRequest{From: "ghost", To: "ravi", Amount: 5}, ErrAccountNotFound},
		"unknown dest":   {TransferRequest{From: "asha", To: "ghost", Amount: 5}, ErrAccountNotFound},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := l.Transfer(c.req)
			if !errors.Is(err, c.want) {
				t.Fatalf("err=%v, want %v", err, c.want)
			}
		})
	}
}

// Concurrent transfers must never overdraw an account or break the books.
func TestConcurrentTransfersNeverOverdraw(t *testing.T) {
	l := newFunded(t) // asha has 100000
	var wg sync.WaitGroup
	var mu sync.Mutex
	succeeded := 0
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, err := l.Transfer(TransferRequest{
				IdempotencyKey: fmt.Sprintf("c-%d", i), From: "asha", To: "ravi", Amount: 1000,
			})
			if err == nil {
				mu.Lock()
				succeeded++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if succeeded != 100 {
		t.Fatalf("succeeded=%d, want exactly 100 (100000 / 1000)", succeeded)
	}
	if asha, _ := l.Balance("asha"); asha != 0 {
		t.Fatalf("asha=%d, want 0", asha)
	}
	if err := l.CheckInvariant(); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPTransferFlow(t *testing.T) {
	srv := NewServer(newFunded(t))
	do := func(method, path, key string, body any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	transfer := map[string]any{"from": "asha", "to": "ravi", "amount": 500}

	if rec := do("POST", "/transfers", "", transfer); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing key: status %d, want 400", rec.Code)
	}
	if rec := do("POST", "/transfers", "h1", transfer); rec.Code != http.StatusCreated {
		t.Fatalf("first: status %d, want 201 (%s)", rec.Code, rec.Body)
	}
	rec := do("POST", "/transfers", "h1", transfer)
	if rec.Code != http.StatusOK || rec.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: status %d replayed=%q, want 200 and true", rec.Code, rec.Header().Get("Idempotent-Replayed"))
	}
	if rec := do("POST", "/transfers", "h2", map[string]any{"from": "ravi", "to": "asha", "amount": 99999}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("overdraft: status %d, want 422", rec.Code)
	}
	if rec := do("GET", "/accounts/asha", "", nil); rec.Code != http.StatusOK {
		t.Fatalf("get account: status %d", rec.Code)
	}
	if rec := do("GET", "/accounts/nobody", "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing account: status %d, want 404", rec.Code)
	}
	if rec := do("POST", "/accounts", "", map[string]any{"id": "system", "name": "x"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("reserved id: status %d, want 400", rec.Code)
	}
	if rec := do("POST", "/accounts", "", map[string]any{"id": "asha", "name": "dup"}); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate account: status %d, want 409", rec.Code)
	}
}

func TestPageIsServed(t *testing.T) {
	srv := NewServer(NewLedger())
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("Payments Ledger")) {
		t.Fatalf("page: status %d", rec.Code)
	}
}

// The page must work without inline script or style, which the CSP forbids.
func TestPageAssets(t *testing.T) {
	srv := NewServer(NewLedger())
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}

	page := get("/")
	if csp := page.Header().Get("Content-Security-Policy"); strings.Contains(csp, "unsafe-inline") {
		t.Errorf("CSP allows inline code: %q", csp)
	}
	for _, path := range []string{"/static/app.js", "/static/style.css"} {
		if rec := get(path); rec.Code != http.StatusOK {
			t.Errorf("GET %s: status %d", path, rec.Code)
		}
	}
}
