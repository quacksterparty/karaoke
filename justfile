set shell := ["bash", "-euo", "pipefail", "-c"]

# Every tool here comes from the flake devshell; this file only orders them.
export CGO_ENABLED := "0"

# Regenerate the templ pages, the sqlc query layer and the browser payload types.
gen:
    templ generate ./...
    sqlc generate
    tygo generate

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

node:
    node --test internal/web/static/*.test.js

# Type-check the browser scripts against the generated payload types. No emit:
# the served assets stay plain .js.
check-js:
    tsc -p tsconfig.json

build:
    go build ./cmd/quackster

# Needs the network: queries the Go vulnerability database.
vuln:
    go run golang.org/x/vuln/cmd/govulncheck@latest ./...

# Music Assistant credentials stay outside the repo. Nothing here reads or
# prints this file; it is only sourced into the dev server's environment.
ma_env := env("HOME", ".") / ".config" / "quackster" / "ma.env"

# Live reload: rebuilds on Go and templ edits. HOST_SECRET defaults to "dev",
# which is only safe because this listens on loopback.
dev:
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
    if [ -n "$(git status --porcelain -- internal/party/partydb 'internal/web/*_templ.go' 'internal/web/static/*-types.ts')" ]; then
        echo "generated code is stale; run 'just gen' and commit the result" >&2
        exit 1
    fi

# What CI runs, cheapest failure first.
ci: gen-check fmt-check lint vet test node check-js build
    @echo "ci: ok"
