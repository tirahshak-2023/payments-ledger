package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"payments-ledger/internal/api"
	"payments-ledger/internal/ledger"
	"payments-ledger/internal/postgres/postgrestest"
)

func call(h http.Handler, method, path, body string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func expect(t *testing.T, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	if rec.Code != status {
		t.Errorf("status %d, want %d: %s", rec.Code, status, rec.Body)
	}
}

func TestTransferFlow(t *testing.T) {
	h := api.New(postgrestest.Open(t))
	expect(t, call(h, "POST", "/accounts", `{"id":"asha","name":"Asha"}`), http.StatusCreated)
	expect(t, call(h, "POST", "/accounts", `{"id":"asha","name":"Again"}`), http.StatusConflict)
	expect(t, call(h, "POST", "/accounts", `{"id":"system","name":"x"}`), http.StatusBadRequest)

	transfer := `{"from":"system","to":"asha","amount":500}`
	expect(t, call(h, "POST", "/transfers", transfer), http.StatusBadRequest)

	first := call(h, "POST", "/transfers", transfer, "Idempotency-Key", "h1")
	expect(t, first, http.StatusCreated)
	replay := call(h, "POST", "/transfers", transfer, "Idempotency-Key", "h1")
	expect(t, replay, http.StatusOK)
	if replay.Header().Get("Idempotent-Replayed") != "true" {
		t.Error("replay is not marked as replayed")
	}
	// Timestamps must read back exactly as they were first reported.
	if first.Body.String() != replay.Body.String() {
		t.Errorf("replay body %s, want %s", replay.Body, first.Body)
	}
	expect(t, call(h, "POST", "/transfers", `{"from":"asha","to":"system","amount":501}`, "Idempotency-Key", "h2"), http.StatusUnprocessableEntity)

	var got struct{ Balance int64 }
	rec := call(h, "GET", "/accounts/asha", "")
	expect(t, rec, http.StatusOK)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Balance != 500 {
		t.Errorf("balance=%d err=%v, want 500", got.Balance, err)
	}
	for _, path := range []string{"/accounts", "/accounts/asha/entries", "/healthz"} {
		expect(t, call(h, "GET", path, ""), http.StatusOK)
	}
	for _, path := range []string{"/accounts/nobody", "/accounts/nobody/entries", "/accounts/a%00b", "/accounts/%ff"} {
		expect(t, call(h, "GET", path, ""), http.StatusNotFound)
	}
}

func TestEmptyEntriesIsAnArray(t *testing.T) {
	h := api.New(postgrestest.Open(t))
	rec := call(h, "GET", "/accounts/system/entries", "")
	if body := strings.TrimSpace(rec.Body.String()); body != "[]" {
		t.Errorf("body=%s, want []", body)
	}
}

// Every case here is refused before storage is touched.
func TestRejectedRequestBodies(t *testing.T) {
	h := api.New(nil)
	cases := []struct {
		name, contentType, body string
		status                  int
	}{
		{"form post from another site", "text/plain", `{"id":"eve","name":"Eve"}`, http.StatusUnsupportedMediaType},
		{"trailing data", "application/json", `{"id":"eve","name":"Eve"} x`, http.StatusBadRequest},
		{"unknown field", "application/json", `{"id":"eve","balance":9}`, http.StatusBadRequest},
		{"too large", "application/json", `{"name":"` + strings.Repeat("e", 1<<17) + `"}`, http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			expect(t, call(h, "POST", "/accounts", c.body, "Content-Type", c.contentType), c.status)
		})
	}
}

type broken struct{ api.Ledger }

func (broken) Accounts(context.Context) ([]ledger.Account, error) {
	return nil, errors.New("dial tcp 10.0.0.5:5432: password authentication failed")
}

func (broken) Ping(context.Context) error { return errors.New("down") }

func TestInternalErrorsAreNotExposed(t *testing.T) {
	h := api.New(broken{})
	rec := call(h, "GET", "/accounts", "")
	expect(t, rec, http.StatusInternalServerError)
	if strings.Contains(rec.Body.String(), "10.0.0.5") {
		t.Errorf("response leaks internals: %s", rec.Body)
	}
	expect(t, call(h, "GET", "/healthz", ""), http.StatusServiceUnavailable)
}

// The page must work without inline script or style, which the CSP forbids.
func TestPageAssets(t *testing.T) {
	h := api.New(nil)
	page := call(h, "GET", "/", "")
	expect(t, page, http.StatusOK)
	if csp := page.Header().Get("Content-Security-Policy"); csp == "" || strings.Contains(csp, "unsafe-inline") {
		t.Errorf("CSP=%q", csp)
	}
	for _, path := range []string{"/static/app.js", "/static/style.css"} {
		expect(t, call(h, "GET", path, ""), http.StatusOK)
	}
}
