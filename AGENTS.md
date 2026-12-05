# AGENTS.md

## Project Overview

CCPeek is a Go CLI that indexes coding-agent history — Claude Code, Pi, Codex CLI, OpenCode, and Cursor — into one session-centric SQLite database and serves a local web UI (React SPA embedded in the binary), an experimental live terminal view (`ccpeek tui`), and an agent-facing query surface (`ccpeek query`, `/api/v1`, `ccpeek mcp`). Every write records a change feed in the archive (`changes` table); the SSE endpoint, `ccpeek query feed --follow` and the TUI all follow it, and one watch lease per archive decides which process re-indexes (see `docs/live-plan.md`). Estimated cost uses the newer of two LiteLLM price lists: the one built into the binary and one the archive stores after `ccpeek pricing update` or the lease holder's daily check (see `docs/pricing-plan.md`). Indexed data is written to `$XDG_DATA_HOME/ccpeek/ccpeek2.db` (defaults to `~/.local/share/ccpeek/ccpeek2.db`); a legacy v1 `ccpeek.db` next to it is imported on first run and never modified. The server binds its port immediately and runs indexing in the background (`/api/v1/ready` flips to 200 when the first pass completes). See `docs/v2-plan.md` for the architecture.

## Commands

All tasks are managed via [just](https://github.com/casey/just). Install tools with `pnpm install`.

| Command          | Purpose                                                                       |
| ---------------- | ----------------------------------------------------------------------------- |
| `just dev`       | Build the UI then run the server with `--open --watch`                        |
| `just build`     | Refresh pricing, run all tests, then build the UI and compile the Go binary   |
| `just ui`        | Build the SPA (`ui/` -> `internal/webui/dist`, embedded via go:embed)         |
| `just ui-dev`    | Vite dev server with HMR, proxying `/api` to a running ccpeek server          |
| `just test`      | Run all tests (unit + e2e)                                                    |
| `just test-unit` | `go test ./...`, plus `internal/webui` again under `withui` (the real embed)  |
| `just test-e2e`  | Playwright e2e tests (builds the UI first, starts the Go server on port 4322) |
| `just lint`      | oxlint with type checking                                                     |
| `just format`    | treefmt via `nix fmt` (gofumpt + prettier + alejandra)                        |
| `just vet`       | `go vet` over both build variants (untagged and `withui`)                     |

Two build variants exist: a plain `go build` produces the API-only
binary, and the `withui` tag produces the full product with the SPA
embedded (see `internal/webui`). `just vet`, `just staticcheck`, and
`just test-unit` run over BOTH — only the tagged pass compiles
`embed_withui.go`, so an untagged-only check leaves the variant every
release ships completely unexamined.

The e2e suite pins every agent root at `testdata/` (via env in `playwright-go.config.ts`) so it never ingests real agent data from the developer's machine.
