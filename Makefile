.PHONY: run test check build
run:
	go run ./cmd/api
test:
	go test -race -cover ./...
check:
	go vet ./...
	go test ./...
build:
	go build -o bin/api ./cmd/api
