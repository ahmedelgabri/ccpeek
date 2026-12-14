# CCPeek CLI reference

[Quick start](../README.md#quick-start) · [Flags](#flags) · [Scan](#secret-scan) · [Export](#export-commands) · [Pricing](#pricing) · [API and MCP](#api-and-mcp) · [Development](#development) · [FAQ](#faq)

## Installation

### Homebrew

```sh
brew install ahmedelgabri/tap/ccpeek
```

### mise

```sh
mise use "github:ahmedelgabri/ccpeek"
```

### Nix Flakes

```sh
# Run directly
nix run github:ahmedelgabri/ccpeek

# Or install into your profile
nix profile install github:ahmedelgabri/ccpeek
```

### Build from source

Requires Go 1.26+, Node.js, pnpm, [just](https://github.com/casey/just) and Playwright's Chromium browser:

```sh
# Clone and build
git clone https://github.com/ahmedelgabri/ccpeek.git
cd ccpeek
pnpm install
pnpm exec playwright install chromium
just build
# Binary is at cmd/ccpeek/ccpeek
```

`just build` uses the checked-in pricing snapshot, runs the full test suite, and compiles with the `withui` build tag. The tag requires the web UI at compile time.

### `go install` (API-only variant)

A plain `go build ./...` or `go install` cannot run the SPA build, so it deliberately produces the **API-only variant**: `/api/v1`, `ccpeek query`, and `ccpeek mcp` work normally, the server logs a warning at startup, and `/` explains what is missing instead of rendering a blank page. Use it for headless/agent-only setups; use any other installation method for the web UI.

### Pre-built binaries

Download from [GitHub Releases](https://github.com/ahmedelgabri/ccpeek/releases). Archives include shell completions and man pages.

## Usage

```sh
# Index detected agent roots and start the web UI
ccpeek

# Open browser automatically
ccpeek --open

# Use a different port
ccpeek --port 8080

# Skip re-indexing on subsequent runs
ccpeek --skip-index

# Index only (no server)
ccpeek --index-only
```

The server reads each agent's data from its default root (for Claude Code, `~/.claude`), writes an index to `$XDG_DATA_HOME/ccpeek/ccpeek2.db`, and serves the web UI at `http://localhost:3000`.

The port binds immediately; indexing runs behind it with progress on stderr, and the UI fills in live as data lands (`/api/v1/ready` answers 200 once the first pass completes). After the first full build, unchanged files are skipped via a size+mtime check without re-reading them, so warm startups stay fast even on multi-GB histories.

### Flags

| Flag                   | Default                           | Description                                                                                                  |
| ---------------------- | --------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| `-p`, `--port`         | `3000`                            | Server port                                                                                                  |
| `--claude-dir`         | `~/.claude`                       | Source directory (Claude data)                                                                               |
| `--index-file`         | derived from `--data-file`        | Actual archive path. Used alone, skips default legacy import                                                 |
| `--data-file`          | `$XDG_DATA_HOME/ccpeek/ccpeek.db` | Legacy import path and compatibility option; see the [FAQ](#faq)                                             |
| `--skip-index`         | `false`                           | Skip indexing, serve existing data                                                                           |
| `--index-only`         | `false`                           | Index and exit                                                                                               |
| `-o`, `--open`         | `false`                           | Open browser after starting                                                                                  |
| `-w`, `--watch`        | `true`                            | Re-index while serving, on filesystem changes (enabled by default; use `--no-watch` to disable)              |
| `--no-watch`           | `false`                           | Do not re-index on filesystem changes while serving                                                          |
| `--rebuild`            | `false`                           | Back up, reparse available sources and repair derived data; retain unavailable and v1-only history           |
| `--prune`              | `false`                           | Remove verifiably missing sources under available roots; access errors and imported v1 sessions are retained |
| `--skip-scan`          | `false`                           | Skip secret scanning after indexing                                                                          |
| `-q`, `--quiet`        | `false`                           | Suppress informational output                                                                                |
| `--no-pricing-refresh` | `false`                           | Do not download LiteLLM's prices once a day while indexing (also `CCPEEK_NO_PRICING_REFRESH=1`)              |

### Archive maintenance

```sh
ccpeek backup /safe/location/archive-backup.db
ccpeek restore /safe/location/archive-backup.db --index-file /path/to/restored.db
ccpeek query archive-status --no-index
```

Restore only writes to a new path. Backups contain plaintext history and may contain credentials. See [archive maintenance](archive-maintenance.md) for upgrade, retention, concurrency and coverage details.

### Shell completions

```sh
# Bash
ccpeek completion bash >/etc/bash_completion.d/ccpeek

# Zsh
ccpeek completion zsh >"${fpath[1]}/_ccpeek"

# Fish
ccpeek completion fish >~/.config/fish/completions/ccpeek.fish
```

Homebrew and Nix installations include completions and man pages automatically.

## Secret scan

Scan indexed data for leaked secrets, API keys, tokens, and passwords. Uses gitleaks detection rules (150+ patterns). Results are stored in the database and viewable in the web UI at `/scan`. The index refreshes incrementally before the scan so newly written history is covered (`--no-index` opts out).

```sh
ccpeek scan
```

Scanning includes stored messages, tool inputs, full stored results and artifacts. Rules changes invalidate prior scan state, and automatic scanning catches up after `--skip-scan` even when no source files changed. A completed scan does not cover unreadable, unsupported, omitted or truncated source content. The scan page and `archive-status` report this limit.

## Export commands

Export shell commands extracted from indexed agent sessions in shell history format.

```sh
# Plain (one command per line)
ccpeek export commands

# Append to zsh history
ccpeek export commands --format zsh >> ~/.zsh_history && fc -R

# Append to bash history
ccpeek export commands --format bash >> ~/.bash_history && history -r

# Append to fish history
ccpeek export commands --format fish >> ~/.local/share/fish/fish_history

# Filter by workspace path or date range
ccpeek export commands --project myapp --from 2025-01-01 --to 2025-06-01
```

## Pricing

Estimated cost comes from LiteLLM's price list. Every release has a copy built in, and ccpeek keeps a newer one in the archive:

```sh
ccpeek pricing update   # download the current prices now
ccpeek pricing reset    # drop the downloaded prices, use the built-in ones
ccpeek query pricing    # which prices are in use, and when they were checked
```

The process that indexes on file changes (`--watch`, `mcp`, `tui`) also checks once a day. It stores the list only when a price changed, and every running ccpeek process switches to the new prices without a restart. Models LiteLLM no longer lists keep their last price, so older sessions stay priced. Turn the daily check off with `--no-pricing-refresh` or `CCPEEK_NO_PRICING_REFRESH=1`; `ccpeek pricing update` still works.

## API and MCP

Every read is available three ways — `ccpeek query` (JSON on the command line), `/api/v1` (HTTP), and `ccpeek mcp` (MCP over stdio) — generated from one shared definition, so the surfaces never drift.

```sh
# Query as JSON (no server needed; exit 3 = valid query, no matches)
ccpeek query sessions --agent codex --since 2026-07-01
ccpeek query session claude-code <session-id>
ccpeek query projects
ccpeek query replay claude-code <session-id>
ccpeek query transcript pi <session-id> --limit 50
ccpeek query usage --group model
ccpeek query search "rate limiting"
ccpeek query event-stats --kind api_error   # errors by class (also on the Insights page)
ccpeek query feed --follow                  # what each index pass changed, as NDJSON

# Serve the UI + API (--watch re-indexes on file changes)
ccpeek --watch

# Live terminal view (experimental)
ccpeek tui

# MCP server over stdio (register: claude mcp add ccpeek -- ccpeek mcp)
ccpeek mcp

# Secret-scan every agent's history (not just Claude's)
ccpeek scan

# Shell-history export, ingest diagnostics, agent cheatsheet
ccpeek export commands --format zsh
ccpeek ingest --latest
ccpeek docs --agents

# Install the ccpeek skill into ~/.claude/skills (or --dir for another harness)
ccpeek skill install
```

Agent data roots resolve as: explicit config > the agent's own env override (`CLAUDE_CONFIG_DIR`, `PI_CODING_AGENT_DIR`, `CODEX_HOME`, `OPENCODE_DATA_DIR`, `ANTIGRAVITY_DATA_DIR`; Cursor has none, so ccpeek honors `CCPEEK_CURSOR_DIR`) > platform defaults.

## Development

Use [Nix](https://nixos.org/) with `nix develop` for a complete dev environment, or install Go 1.26+, Node.js, pnpm, and [just](https://github.com/casey/just) manually.

```sh
pnpm install

# Run dev server (builds the UI, opens browser)
just dev

# Vite dev server with HMR against a running ccpeek
just ui-dev

# Run all tests
just test

# Run unit tests only
just test-unit

# Run e2e tests only
just test-e2e

# Lint
just lint

# Format
just format
```

Before a release, run `just update-pricing` to refresh the baseline from LiteLLM. Review the changes to `internal/pricing/snapshot.json`, run `just build`, and commit the snapshot before bumping the version. Runtime pricing updates only change the archive.

## FAQ

### I used ccpeek before — what happens to my old (v1) data?

CCPeek is a session-centric, multi-agent rewrite of the original single-agent tool, and it upgrades automatically on first run — no steps, no flags. It ingests your detected agent roots into a new index (`ccpeek2.db`, written alongside the old `ccpeek.db`) and imports the v1-only data that cannot be re-derived from source files: sessions whose sources were deleted, and your scan-ignore flags. The v1 database is opened read-only and never modified, so rolling back is just running the old version.

### Do my old bookmarks and URLs still work?

Yes. Every legacy URL (`/projects/…`, `/plans/`, `/commands/`, session bookmarks, the `/v2/` preview mount) permanently redirects to its session-centric equivalent.

### Where is the database stored, and what is `--data-file`?

The index lives at `$XDG_DATA_HOME/ccpeek/ccpeek2.db`. Use `--index-file` to select an existing or new archive directly. `--data-file` names the legacy database path and derives the current index as a sibling, mapping `ccpeek.db` to `ccpeek2.db` and `x.db` to `x.v2.db`. A legacy file at that path is imported once, read-only. Do not point `--data-file` at a current index.

### Why is `--watch-interval` ignored?

It is accepted for backward compatibility only. `--watch` uses filesystem notifications and periodic rescans. On macOS it uses bounded per-file watches and adaptive polling rather than opening a descriptor for every historical file.
