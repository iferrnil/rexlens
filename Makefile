BINARY_NAME := rexeditor
GO := go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -ldflags "-X main.version=$(VERSION)"

.PHONY: all build clean test vet lint fmt help

all: fmt vet test build

## build: Build the rexeditor CLI binary
build:
	@mkdir -p bin
	$(GO) build $(LDFLAGS) -o bin/$(BINARY_NAME) ./cmd/rexeditor

## clean: Remove build and coverage artifacts
clean:
	rm -rf bin/ coverage.out coverage.html

## test: Run all unit tests with race detector
test:
	$(GO) test -v -race -coverprofile=coverage.out ./...

## vet: Run go vet
vet:
	$(GO) vet ./...

## lint: Run golangci-lint
lint:
	golangci-lint run ./...

## fmt: Format all Go source files
fmt:
	gofmt -s -w .

## help: Show available make targets
help:
	@sed -n 's/^##//p' $(MAKEFILE_LIST) | column -t -s ':' | sed -e 's/^/ /'
