GOLANGCI := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
GOVULNCHECK := go run golang.org/x/vuln/cmd/govulncheck@v1.11.0
PLATFORMS := darwin/arm64 darwin/amd64 linux/arm64 linux/amd64
FUZZTIME ?= 10s

.PHONY: notices build web demo check check-go check-web check-benchmarks check-commits check-notices test race fuzz browser bench release hooks clean

build: web
	CGO_ENABLED=0 go build -trimpath -o bin/redelivery ./cmd/redelivery

web: web/node_modules
	cd web && npm run build

web/node_modules: web/package.json web/package-lock.json
	cd web && npm ci
	touch $@

demo: build
	./bin/redelivery demo

check: check-commits check-benchmarks check-web check-notices build check-go race fuzz browser

check-commits:
	scripts/check-commit-message-test.sh

check-benchmarks:
	node scripts/bench-tables.mjs --check

check-go:
	go mod tidy -diff
	go mod verify
	go vet ./...
	$(GOLANGCI) run ./...
	$(GOVULNCHECK) ./...

check-web: web/node_modules
	cd web && npm run check
	cd web && npm audit --audit-level=low

check-notices: notices
	git diff --exit-code THIRD_PARTY_NOTICES.md

test:
	go test ./...

race:
	go test -race ./...

fuzz:
	go test ./internal/trace -run '^$$' -fuzz FuzzDecode -fuzztime $(FUZZTIME) -fuzzminimizetime 10x
	go test ./internal/queue -run '^$$' -fuzz FuzzQueueMatchesModel -fuzztime $(FUZZTIME) -fuzzminimizetime 10x

browser: build
	cd web && npx playwright install chromium-headless-shell
	cd web && npm run test:browser

bench: build
	mkdir -p docs/benchmarks
	node scripts/bench.mjs docs/benchmarks/backend.json
	cd web && npx playwright install chromium-headless-shell
	cd web && BENCH_OUTPUT=../docs/benchmarks/inspector.json npm run bench
	node scripts/bench-tables.mjs

release:
	scripts/release.sh $(PLATFORMS)

notices: web/node_modules
	scripts/notices.sh

hooks:
	git config core.hooksPath .githooks

clean:
	rm -rf bin dist web/test-results web/playwright-report internal/inspector/dist/assets
	rm -f internal/inspector/dist/index.html internal/inspector/dist/icon.svg
