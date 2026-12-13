package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"payments-ledger/web"
)

func servePage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
	http.ServeFileFS(w, r, web.Files, "index.html")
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
