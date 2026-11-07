export CGO_ENABLED = 0
export NEXT_TELEMETRY_DISABLED = 1

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null | sed 's/^v//' || echo dev)
GO_LDFLAGS := -s -w -X main.version=$(VERSION)
# Admin UI version badge (Layout.tsx) falls back to "0.0" when unset, since
# Next.js only inlines NEXT_PUBLIC_* vars that are present at build time.
export NEXT_PUBLIC_VERSION = $(VERSION)

.PHONY: build
build: build-admin
	go build -ldflags "$(GO_LDFLAGS)" ./cmd/lynx

.PHONY: build-admin
build-admin:
	cd admin && \
	npm ci --legacy-peer-deps && \
	npm run export && \
	rm -rf ../cmd/lynx/admin && \
	mv dist ../cmd/lynx/admin

.PHONY: check
# noembed: build/test the Go code without the embedded admin UI (a build
# artifact), so `make check` works from a clean tree without `make build-admin`.
check:
	go build -tags noembed ./cmd/... ./pkg/...
	go test -tags noembed ./cmd/... ./pkg/...
	CGO_ENABLED=1 go test -race -tags noembed ./cmd/... ./pkg/...
	go vet -tags noembed ./cmd/... ./pkg/...
	cd admin && npm ci --legacy-peer-deps && npm run lint && npm run typecheck && npm test

# Match .github/workflows/lint.yml. Running from source uses the selected Go
# toolchain instead of a prebuilt linter that may be too old for the stdlib.
.PHONY: lint-go
lint-go:
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run --timeout=5m ./cmd/... ./pkg/...

.PHONY: clean
clean:
	rm -f lynx
	rm -rf ./cmd/lynx/admin
	rm -rf ./admin/dist
	rm -rf ./admin/.next