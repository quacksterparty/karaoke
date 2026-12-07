set shell := ["bash", "-euo", "pipefail", "-c"]

# Every tool here comes from the flake devshell; this file only orders them.
export CGO_ENABLED := "0"

# Regenerate the templ pages and the sqlc query layer.
gen:
    templ generate ./...
    sqlc generate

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

build:
    go build ./cmd/quackster

# Needs the network: queries the Go vulnerability database.
vuln:
    go run golang.org/x/vuln/cmd/govulncheck@latest ./...

# Regenerate, then fail when the committed output moved.
gen-check: gen
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -n "$(git status --porcelain -- internal/party/partydb 'internal/web/*_templ.go')" ]; then
        echo "generated code is stale; run 'just gen' and commit the result" >&2
        exit 1
    fi

# What CI runs, cheapest failure first.
ci: gen-check fmt-check lint vet test node build
    @echo "ci: ok"
