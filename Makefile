ARCH ?= amd64
REVIVE := github.com/mgechev/revive@v1.13.0
GOSEC := github.com/securego/gosec/v2/cmd/gosec@v2.22.11

.PHONY: check lint security test-race build browser

check: lint security
	go vet ./...

lint:
	@files="$$(gofmt -l .)" || exit 1; \
		if [ -n "$$files" ]; then echo "Run gofmt on:"; echo "$$files"; exit 1; fi
	go mod tidy -diff
	go run $(REVIVE) -set_exit_status ./...

security:
	go run $(GOSEC) ./...

test-race:
	CGO_ENABLED=1 go test -race -count=1 ./...

build:
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARCH) go build -trimpath -o dist/finplan-linux-$(ARCH) ./cmd/finplan

browser:
	CGO_ENABLED=0 go build -o dist/finplan$(shell go env GOEXE) ./cmd/finplan
	cd browser && npm ci --ignore-scripts && npx playwright install --only-shell $(PLAYWRIGHT_FLAGS) chromium
	cd browser && npm test
