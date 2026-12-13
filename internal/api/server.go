// Package api serves the ledger over HTTP, along with the payments page.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"payments-ledger/internal/ledger"
	"payments-ledger/web"
)

const requestTimeout = 5 * time.Second

// Ledger is the storage the handlers need.
type Ledger interface {
	CreateAccount(ctx context.Context, id, name string) (ledger.Account, error)
	Account(ctx context.Context, id string) (ledger.Account, error)
	Accounts(ctx context.Context) ([]ledger.Account, error)
	Entries(ctx context.Context, id string) ([]ledger.Entry, error)
	Transfer(ctx context.Context, req ledger.TransferRequest) (ledger.Journal, bool, error)
	Ping(ctx context.Context) error
}

type server struct {
	ledger Ledger
}

// New returns the handler for the whole application.
func New(l Ledger) http.Handler {
	s := &server{ledger: l}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", servePage)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(web.Files)))
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("POST /accounts", s.createAccount)
	mux.HandleFunc("GET /accounts", s.listAccounts)
	mux.HandleFunc("GET /accounts/{id}", s.getAccount)
	mux.HandleFunc("GET /accounts/{id}/entries", s.listEntries)
	mux.HandleFunc("POST /transfers", s.createTransfer)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		defer cancel()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

func servePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
	http.ServeFileFS(w, r, web.Files, "index.html")
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	if err := s.ledger.Ping(r.Context()); err != nil {
		slog.Error("health check failed", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *server) createAccount(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.ID == ledger.SystemAccount {
		writeError(w, http.StatusBadRequest, `id "system" is reserved`)
		return
	}
	a, err := s.ledger.CreateAccount(r.Context(), body.ID, body.Name)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

func (s *server) listAccounts(w http.ResponseWriter, r *http.Request) {
	accounts, err := s.ledger.Accounts(r.Context())
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, accounts)
}

func (s *server) getAccount(w http.ResponseWriter, r *http.Request) {
	a, err := s.ledger.Account(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": a, "balance": a.Balance})
}

func (s *server) listEntries(w http.ResponseWriter, r *http.Request) {
	entries, err := s.ledger.Entries(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *server) createTransfer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		From   string `json:"from"`
		To     string `json:"to"`
		Amount int64  `json:"amount"`
	}
	if !decode(w, r, &body) {
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		writeError(w, http.StatusBadRequest, "Idempotency-Key header is required")
		return
	}
	j, replayed, err := s.ledger.Transfer(r.Context(), ledger.TransferRequest{
		IdempotencyKey: key, From: body.From, To: body.To, Amount: body.Amount,
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	status, header := http.StatusCreated, "false"
	if replayed {
		status, header = http.StatusOK, "true"
	}
	w.Header().Set("Idempotent-Replayed", header)
	writeJSON(w, status, j)
}

// decode reads a single JSON object. Requiring the JSON content type also means
// another website cannot post here without a CORS preflight, which we never
// grant.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid JSON body: unexpected data after object")
		return false
	}
	return true
}

var statuses = []struct {
	err    error
	status int
}{
	{ledger.ErrAccountNotFound, http.StatusNotFound},
	{ledger.ErrAccountExists, http.StatusConflict},
	{ledger.ErrInsufficientFunds, http.StatusUnprocessableEntity},
	{ledger.ErrIdempotencyClash, http.StatusUnprocessableEntity},
	{ledger.ErrBalanceLimit, http.StatusUnprocessableEntity},
	{ledger.ErrInvalidAmount, http.StatusBadRequest},
	{ledger.ErrSameAccount, http.StatusBadRequest},
	{ledger.ErrInvalidAccountID, http.StatusBadRequest},
	{ledger.ErrInvalidName, http.StatusBadRequest},
	{ledger.ErrInvalidKey, http.StatusBadRequest},
}

// fail reports domain errors to the client. Anything else is logged and hidden,
// since database errors can expose internals.
func fail(w http.ResponseWriter, r *http.Request, err error) {
	for _, s := range statuses {
		if errors.Is(err, s.err) {
			writeError(w, s.status, err.Error())
			return
		}
	}
	slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
