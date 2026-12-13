export TEST_DATABASE_URL ?= postgres://ledger:ledger@127.0.0.1:5433/ledger?sslmode=disable
export DATABASE_URL ?= postgres://ledger:ledger@127.0.0.1:5433/ledger?sslmode=disable

.PHONY: db run test fuzz bench

db:
	docker compose up -d --wait

run: db
	go run .

test: db
	go vet ./...
	go test -race ./...

fuzz: db
	go test ./internal/postgres -run '^$$' -fuzz FuzzTransfers -fuzztime 1m

bench: db
	go test ./internal/postgres -run '^$$' -bench Transfer
