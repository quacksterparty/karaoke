set shell := ["bash", "-euo", "pipefail", "-c"]

# Every tool here comes from the flake devshell; this file only orders them.
export CGO_ENABLED := "0"

default:
    @just --list

# Regenerate the sqlc query layer and the browser payload types.
gen:
    sqlc generate
    tygo generate

# Install the pinned Svelte toolchain. The lockfile is the only version source.
frontend-deps:
    pnpm --dir frontend install --frozen-lockfile

# Clear the previous build, keeping the committed .gitkeep the Go embed needs.
frontend-clean:
    rm -rf internal/web/appstatic/index.html internal/web/appstatic/assets

# Build the Svelte app into internal/web/appstatic before Go embeds it.
frontend-build: frontend-deps frontend-assets

[private]
frontend-assets: frontend-clean
    pnpm --dir frontend run build

# Air already starts with the locked frontend dependencies installed.
[private]
dev-build: frontend-assets
    go build -o ./.air-tmp/quackster-karaoke ./cmd/quackster

# Strict TypeScript and component checks over app and tests, then the tests.
frontend-check: frontend-deps
    pnpm --dir frontend run check
    pnpm --dir frontend run test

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
    go build -o ./quackster-karaoke ./cmd/quackster

# Build and test the embedded app without using Music Assistant.
browser: build
    pnpm --dir frontend run test:e2e

# Needs the network: queries the Go vulnerability database.
vuln:
    go run golang.org/x/vuln/cmd/govulncheck@latest ./...

# Music Assistant credentials stay outside the repo. Nothing here reads or
# prints this file; it is only sourced into the dev server's environment.
ma_env := env("HOME", ".") / ".config" / "quackster" / "ma.env"

# Start on loopback with a deterministic fake player, even if MA is configured elsewhere.
dev: (dev-mode "fake")

# Opt in to the real Music Assistant backend and use a separate database.
dev-ma: (dev-mode "ma")

[private]
dev-mode mode: frontend-deps
    #!/usr/bin/env bash
    set -euo pipefail
    if [[ "{{mode}}" == ma ]]; then
        set -a
        if [[ -f "{{ma_env}}" ]]; then . "{{ma_env}}"; fi
        set +a
        : "${MA_TOKEN:?Set MA_TOKEN or configure {{ma_env}}}"
        : "${MA_URL:?Set MA_URL or configure {{ma_env}}}"
        export DATA_DIR="${DATA_DIR:-./data}"
    else
        unset MA_URL MA_TOKEN MA_PLAYER_ID
        export DATA_DIR="${DATA_DIR:-./data/fake}"
    fi
    export HOST_SECRET="${HOST_SECRET:-dev}"
    export LISTEN_ADDR="${LISTEN_ADDR:-127.0.0.1:${DEV_PORT:-8080}}"
    export PUBLIC_URL="${PUBLIC_URL:-http://$LISTEN_ADDR}"
    exec air

# Regenerate, then fail when the committed output moved.
gen-check: gen
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -n "$(git status --porcelain -- internal/party/partydb 'frontend/src/lib/api-types.ts' 'frontend/src/lib/lyric-types.ts')" ]; then
        echo "generated code is stale; run 'just gen' and commit the result" >&2
        exit 1
    fi

# What CI runs, cheapest failure first.
ci: gen-check fmt-check lint vet test frontend-check browser
    @echo "ci: ok"
