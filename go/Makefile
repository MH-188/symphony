.PHONY: all build test fmt vet lint tidy run

all: tidy fmt vet test build

build:
	go build ./...

test:
	go test ./...

fmt:
	gofmt -w .

vet:
	go vet ./...

tidy:
	go mod tidy

# Run the service against the example workflow.
run: build
	go run ./cmd/symphony ./WORKFLOW.md
