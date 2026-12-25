export CGO_ENABLED = 0
GOFLAGS_RELEASE = -trimpath -ldflags "-s -w"

.PHONY: build build-all web test

build: web
	go build $(GOFLAGS_RELEASE) -o bin/subhub ./cmd/subhub

build-all: web
	GOOS=linux GOARCH=amd64 go build $(GOFLAGS_RELEASE) -o bin/subhub-linux-amd64 ./cmd/subhub
	GOOS=linux GOARCH=arm64 go build $(GOFLAGS_RELEASE) -o bin/subhub-linux-arm64 ./cmd/subhub

# Vite empties dist, so the marker that keeps go:embed working is restored.
web:
	cd web && pnpm install --frozen-lockfile && pnpm build
	touch web/dist/.gitkeep

test:
	go vet ./...
	go test ./...
	cd web && pnpm install --frozen-lockfile && pnpm typecheck && pnpm test
