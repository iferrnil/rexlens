BINARY_NAME := rexlens
INSTALL_DIR := $(HOME)/.local/bin
REX_PLUGIN_DIR := $(HOME)/.config/rex/plugins
GO := go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -ldflags "-X main.version=$(VERSION)"

.PHONY: all build install uninstall clean test vet lint fmt help

all: fmt vet test build

## build: Build the rexlens CLI binary
build:
	@mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath $(LDFLAGS) -o bin/$(BINARY_NAME) ./cmd/rexlens

## install: Build and install rexlens binary and Rex Lua plugin
install: build
	@mkdir -p $(INSTALL_DIR) $(REX_PLUGIN_DIR)
	rm -f $(INSTALL_DIR)/$(BINARY_NAME)
	install -m 755 bin/$(BINARY_NAME) $(INSTALL_DIR)/$(BINARY_NAME)
	cp rex/rexlens.lua $(REX_PLUGIN_DIR)/rexlens.lua

## uninstall: Remove installed rexlens binary and Rex Lua plugin
uninstall:
	rm -f $(INSTALL_DIR)/$(BINARY_NAME) $(REX_PLUGIN_DIR)/rexlens.lua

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
