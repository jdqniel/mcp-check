VERSION ?= $(shell git describe --tags --match 'v*.*.*' --always --dirty 2>/dev/null)
LDFLAGS := -s -w -X github.com/jdqniel/mcp-check/internal/cli.Version=$(VERSION)

.PHONY: build test lint check demo demo-tap dist

build: ## Build bin/mcp-check
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/mcp-check ./cmd/mcp-check

test: ## Run all tests, including end-to-end, with the race detector
	go test -race ./...

lint: ## Check formatting and run static analysis
	@test -z "$$(gofmt -l .)" || { echo "run gofmt on:"; gofmt -l .; exit 1; }
	go vet ./...
	@if command -v golangci-lint >/dev/null; then golangci-lint run; \
	else echo "golangci-lint not installed, skipped (CI runs it)"; fi

check: lint test build ## Run before every commit

dist: ## Build the release archives and Homebrew formula into dist/
	scripts/build-release.sh "$(VERSION)" dist

demo: build ## Check the mock server
	bin/mcp-check run -c examples/mock/mcp-check.yaml

demo-tap: build ## Tap a mock server with a live view on :8787; type JSON-RPC on stdin
	go build -o bin/mockserver ./internal/tap/mockserver
	bin/mcp-check tap --ui :8787 -- bin/mockserver
