GO       ?= go
BUF      := $(GO) tool -modfile=tools/go.mod buf
# Keep in step with the version in .github/workflows/ci.yml.
GOLANGCI_LINT_VERSION := v2.15.0
GOLANGCI_LINT := $(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
# The product version lives in VERSION; `make VERSION=...` or the environment overrides it.
VERSION  ?= v$(shell cat VERSION 2>/dev/null || echo 0.0.0-dev)
LDFLAGS  := -s -w -X github.com/Soo-de/suiro/internal/version.Version=$(VERSION)
IMAGE    ?= suiro
CHART    := deploy/helm/suiro
# The chart's required values; neither is a secret.
CHART_SET := --set githubApp.appId=1 --set githubApp.existingSecret=suiro-github-app
PROGRAMS := server git-collector renderer cloud-collector suiro

.DEFAULT_GOAL := help

.PHONY: help
help: ## List targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-16s %s\n", $$1, $$2}'

.PHONY: build
build: generate ## Build every program into bin/
	@mkdir -p bin
	@for p in $(PROGRAMS); do \
		CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/$$p ./cmd/$$p || exit 1; \
	done

.PHONY: image
image: ## Build the container image $(IMAGE):$(VERSION) for this machine's platform (needs Docker)
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) .

.PHONY: chart-check
chart-check: ## Lint and render the Helm chart with its default, external-database, cloud-collector and lab values (needs helm)
	helm lint --strict $(CHART) $(CHART_SET)
	helm template suiro $(CHART) $(CHART_SET) > /dev/null
	helm template suiro $(CHART) $(CHART_SET) --set database.url=postgres://suiro@db.example.org:5432/suiro > /dev/null
	helm template suiro $(CHART) $(CHART_SET) --set cloudCollector.enabled=true > /dev/null
	helm lint --strict $(CHART) $(CHART_SET) -f deploy/lab/values.yaml
	helm template suiro $(CHART) $(CHART_SET) -f deploy/lab/values.yaml > /dev/null

.PHONY: test
test: generate ## Run all tests
	$(GO) test ./...

.PHONY: bundles
bundles: generate ## Write each conformance scenario as a bundle file into bin/bundles/
	rm -rf $(CURDIR)/bin/bundles
	$(GO) test ./internal/conformance -run '^TestExportBundles$$' -count=1 -args -export-bundles=$(CURDIR)/bin/bundles

.PHONY: serve
serve: bundles ## Run the server in bundle mode on the conformance bundles
	SUIRO_BUNDLE_DIR=$(CURDIR)/bin/bundles $(GO) run ./cmd/server

.PHONY: test-race
test-race: generate ## Run all tests with the race detector, as CI does
	$(GO) test -race ./...

.PHONY: vet
vet: generate ## Run go vet
	$(GO) vet ./...

.PHONY: lint
lint: generate ## Run golangci-lint at the version CI pins
	$(GOLANGCI_LINT) run

.PHONY: fmt
fmt: ## Format Go code
	gofmt -w cmd internal

.PHONY: generate
generate: ## Generate gRPC code from proto/ into internal/gen/ (git-ignored)
	$(BUF) generate

.PHONY: proto-lint
proto-lint: ## Lint the .proto contracts
	$(BUF) lint

.PHONY: proto-breaking
proto-breaking: ## Check the .proto contracts against main for breaking changes
	$(BUF) breaking --against '.git#branch=main'

.PHONY: tidy
tidy: generate ## Tidy both modules (generated code first, or tidy drops the gRPC requirements)
	$(GO) mod tidy
	cd tools && $(GO) mod tidy

.PHONY: clean
clean: ## Remove build and generated output
	rm -rf bin internal/gen
