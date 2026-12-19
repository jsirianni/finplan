ARCH ?= amd64
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0

.PHONY: check lint security test-race build browser generate-api check-api

generate-api:
	go generate ./internal/web

.PHONY: govulncheck
govulncheck:
	sh scripts/govulncheck.sh

check-api: generate-api
	@git ls-files --error-unmatch internal/web/static/openapi.json >/dev/null && \
		git diff --exit-code HEAD -- internal/web/static/openapi.json || { \
		echo 'API documentation is stale. Run make generate-api and commit internal/web/static/openapi.json.' >&2; \
		exit 1; \
	}

check: lint

lint: verify-modules
	@files="$$(gofmt -l .)" || exit 1; \
		if [ -n "$$files" ]; then echo "Run gofmt on:"; echo "$$files"; exit 1; fi
	go mod tidy -diff
	$(GOLANGCI_LINT) run ./...

security:
	$(GOLANGCI_LINT) run --enable-only=gosec ./...

RACE_RUNNER ?= go test
test-race:
	CGO_ENABLED=1 $(RACE_RUNNER) -race -count=1 -shuffle=on ./...

build:
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARCH) go build -trimpath -o dist/finplan-linux-$(ARCH) ./cmd/finplan

.PHONY: benchmark
benchmark:
	go test -run='^$$' -bench=. -benchmem -count=10 -p=1 ./internal/web ./internal/storage

.PHONY: browser-setup browser-smoke

browser-setup:
	CGO_ENABLED=0 go build -o dist/finplan$(shell go env GOEXE) ./cmd/finplan
	cd browser && npm ci --ignore-scripts

browser: browser-setup
	cd browser && npx playwright install --only-shell $(PLAYWRIGHT_FLAGS) chromium
	cd browser && npm test

browser-smoke: browser-setup
	cd browser && npx playwright install $(PLAYWRIGHT_FLAGS) firefox webkit
	cd browser && npm test -- --config=smoke.config.mjs

.PHONY: verify-modules
verify-modules:
	go mod download
	go mod verify
