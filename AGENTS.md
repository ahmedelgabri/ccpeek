# AGENTS.md

ccpeek indexes coding-agent history (Claude Code, Pi, Codex, OpenCode, Cursor) into one SQLite archive and serves it as an embedded React SPA, a TUI (`ccpeek tui`) and an agent API (`ccpeek query`, `/api/v1`, `ccpeek mcp`). Tasks are in the justfile (`just --list`).

- Use `jj`, not `git`: the repo is a colocated jj repo.
- Check both build variants: plain and `withui`. `just vet`, `just staticcheck` and `just test-unit` do; a bare `go test ./...` misses the variant releases ship.
- The archive is not a cache: change the schema with a migration, never by wiping or rebuilding it.
- Every write records its change in the `changes` table, in the same transaction as the data; live views depend on it.
- A push to `main` that changes the version in `flake.nix` publishes a release.
- Design decisions: `docs/design.md`.
