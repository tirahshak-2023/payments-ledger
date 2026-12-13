export TEST_DATABASE_URL ?= postgres://ledger:ledger@127.0.0.1:5433/ledger?sslmode=disable
export DATABASE_URL ?= postgres://ledger:ledger@127.0.0.1:5433/ledger?sslmode=disable

.PHONY: up db run test fuzz bench

up:
	docker compose up -d --build

db:
	docker compose up -d --wait db

run: db
	go run .

test: db
	go vet ./...
	go test -race ./...

fuzz: db
	go test ./internal/postgres -run '^$$' -fuzz FuzzTransfers -fuzztime 1m

bench: db
	go test ./internal/postgres -run '^$$' -bench Transfer
