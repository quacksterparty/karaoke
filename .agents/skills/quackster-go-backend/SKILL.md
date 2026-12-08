---
name: quackster-go-backend
description: "Write, review, or debug Quackster's Go backend: net/http handlers, API contracts, SQLite/sqlc, playback and lyric workers, Music Assistant adapters, and Go tests. Use for backend Go or SQL changes in this repository."
---

# Quackster Go backend

Start with the handler or entry point, its nearest test, and the domain code it calls. Follow existing package boundaries before adding a helper. See [the README layout](../../../README.md#layout) for package ownership and [the migration guide](../../../docs/svelte-migration-plan.md#1-architecture-and-invariants) for the browser contract.

## Keep Go code direct

Use the upstream [Go code style skill](../golang-code-style/SKILL.md) for readability, control flow, and function design. When its general advice conflicts with this repo's conventions or existing tooling, follow this repo.

- Prefer concrete types, early error returns, and the standard library. Introduce a small, consumer-owned interface only for a real boundary, such as a playback target or catalog provider. Use the existing fake before adding seams for tests.
- Wrap errors with `%w` when adding useful context and use `errors.Is` or `errors.As` to classify them. Keep domain errors independent of HTTP. Map them to stable API error codes at the handler, and don't return provider errors or log secrets.
- Pass `context.Context` through database and provider calls. If code starts a goroutine, timer, or subscription, make the owner responsible for stopping it on shutdown or cancellation. Keep provider I/O outside SQLite transactions.

## Protect backend behavior

- **HTTP (`internal/web/`):** Reuse the `net/http` route, session, and JSON helpers. Check caller role and ownership server-side; UI capabilities aren't authorization. Preserve Origin checks, stable error codes, response statuses, and the distinction between absent fields, null, and empty arrays. Keep IDs and revisions decimal strings on the wire.
- **SQLite (`internal/party/`):** Edit handwritten SQL in `internal/party/queries/`, not generated `partydb` files. Keep state changes and their revision bump in the same transaction. Publish invalidations only after a successful commit. A snapshot's revision must describe the data it carries.
- **Playback and lyrics:** The engine owns transitions, and `play_id` identifies a playback attempt, not a catalog track. A delayed skip, lyric step, or end event must not affect a newer attempt. Test the transition alongside the happy path. Use the fake player and catalog unless the user explicitly requests real-service verification.
- **Generated contracts:** Edit Go DTOs under `internal/web/api/` for wire changes. Run `just gen` after a SQL or DTO edit and review the generated changes beside their source. Never hand-edit the generated Go or TypeScript types.

## Verify behavior

- Add a focused regression using the nearest fixture: real handlers with `httptest`, a temporary SQLite store, or the fake player. Assert the visible outcome (status, error code, queue order, or active attempt), not which helper ran. Use a channel or fake clock to control timing instead of sleeping.
- Start with `CGO_ENABLED=0 go test ./internal/web ./internal/party`, or the package you touched. From the Nix devshell, run `just fmt-check`, `just lint`, `just vet`, and `just test` for a wider check. Run `just frontend-check` if the wire contract changed. Add `go test -race` where the checkout has a CGO-enabled toolchain with a C compiler.
- Keep existing `goleak` checks effective: close test fixtures and wait for workers to exit. If a check needs tools or a service you don't have, report it as unrun rather than weakening the test.
