package main

import (
	_ "embed"
	"log"
	"net/http"
	"os"
	"time"
)

//go:embed index.html
var pageHTML []byte

func servePage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'")
	_, _ = w.Write(pageHTML)
}

func main() {
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	ledger := NewLedger()
	srv := &http.Server{
		Addr:              addr,
		Handler:           NewServer(ledger),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("payments ledger listening on %s", addr)
	log.Fatal(srv.ListenAndServe())
}
