set shell := ["bash", "-euo", "pipefail", "-c"]

# Every tool here comes from the flake devshell; this file only orders them.
export CGO_ENABLED := "0"

# Regenerate the sqlc query layer and the browser payload types.
gen:
    sqlc generate
    tygo generate

# Install the pinned Svelte toolchain. The lockfile is the only version source.
frontend-deps:
    npm --prefix frontend ci

# Clear the previous build, keeping the committed .gitkeep the Go embed needs.
frontend-clean:
    rm -rf internal/web/appstatic/index.html internal/web/appstatic/assets

# Build the Svelte app into internal/web/appstatic before Go embeds it.
frontend-build: frontend-clean frontend-deps
    npm --prefix frontend run build

# Strict TypeScript and component checks over app and tests, then the tests.
frontend-check: frontend-deps
    npm --prefix frontend run check
    npm --prefix frontend run test

# Format Go and Nix: gofmt, nixfmt, statix, deadnix.
fmt:
    treefmt

# Fail when any file is unformatted.
fmt-check:
    treefmt --fail-on-change

lint:
    golangci-lint run

vet:
    go vet ./...

test:
    go test ./...

build: frontend-build
    go build ./cmd/quackster

# Uses the assembled binary; never starts the real Music Assistant backend.
browser:
    npm --prefix frontend run test:e2e

# Needs the network: queries the Go vulnerability database.
vuln:
    go run golang.org/x/vuln/cmd/govulncheck@latest ./...

# Music Assistant credentials stay outside the repo. Nothing here reads or
# prints this file; it is only sourced into the dev server's environment.
ma_env := env("HOME", ".") / ".config" / "quackster" / "ma.env"

# Build the initial embedded bundle before Air starts. Run 'just frontend-build'
# after frontend edits so Air sees new assets. The dev secret is safe on loopback only.
dev: frontend-build
    #!/usr/bin/env bash
    set -euo pipefail
    set -a
    if [[ -f "{{ma_env}}" ]]; then . "{{ma_env}}"; fi
    set +a
    MA_URL="${MA_URL:-https://music.peeraten.net}" \
    HOST_SECRET="${HOST_SECRET:-dev}" \
    air

# Regenerate, then fail when the committed output moved.
gen-check: gen
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -n "$(git status --porcelain -- internal/party/partydb 'frontend/src/lib/api-types.ts' 'frontend/src/lib/lyric-types.ts')" ]; then
        echo "generated code is stale; run 'just gen' and commit the result" >&2
        exit 1
    fi

# What CI runs, cheapest failure first.
ci: gen-check fmt-check lint vet test frontend-check build
    @echo "ci: ok"
