# Kurix build targets. Run `make help` for a summary.

BINARY  := kurix
PKG     := github.com/magnuscloud/kurix
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X $(PKG)/internal/version.Version=$(VERSION) \
	-X $(PKG)/internal/version.Commit=$(COMMIT) \
	-X $(PKG)/internal/version.Date=$(DATE)
IMAGE   ?= kurix:$(VERSION)

.PHONY: refresh-prices help build build-go ui test test-go test-ui test-launcher lint run demo docker clean

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-10s %s\n", $$1, $$2}'

build: ui build-go ## Build the UI and a single binary with the UI embedded

build-go: ## Build the Go binary only (UI is embedded if web/dist was built)
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/kurix

ui: ## Build the React UI into web/dist
	cd web && npm ci && npm run build

test: test-go test-ui test-launcher ## Run all tests

test-go: ## Run Go tests
	go test -race ./...

test-launcher: ## Test the kurix.cjs launcher
	node --test test/launcher.test.cjs

test-ui: ## Type-check and test the UI
	cd web && npm run typecheck && npm test

refresh-prices: ## Refresh the built-in FinOps price table from the AWS and Azure price APIs (needs pricing:GetProducts)
	go run ./cmd/refreshprices

lint: ## Run go vet and check formatting
	go vet ./...
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)

run: build-go ## Run the server against the current kubeconfig context
	./bin/$(BINARY) serve

demo: build ## Run the server against the built-in synthetic cluster
	./bin/$(BINARY) serve --demo

docker: ## Build the container image
	docker build -t $(IMAGE) --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) .

clean: ## Remove build output
	go clean
	cd web && npm run clean
