# CCPeek

Explore your coding-agent history. A local web app that indexes
**Claude Code, Pi, Codex CLI, OpenCode, and Antigravity** sessions (plus
**Cursor**, experimental — see the capability matrix below) into one
session-centric database — conversations, plans, todos, tasks, shell
snapshots, file history, paste cache, memories, and commands — with real
token usage and estimated cost, plus an agent-facing query surface
(`ccpeek query`, `/api/v1`, `ccpeek mcp`), live updates, and an experimental live terminal view (`ccpeek tui`). Everything stays on this machine. The one network request is a daily download of LiteLLM's public price list, which `--no-pricing-refresh` turns off.

<img width="1728" height="1085" alt="Screenshot 2026-07-28 at 14 38 11" src="https://github.com/user-attachments/assets/734e5f7d-207a-4b60-8df3-b32a49f11349" />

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

### Build from source (full product)

Requires Go 1.26+, Node.js, pnpm, and Playwright's Chromium browser:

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

Before a release, run `just update-pricing` to refresh the baseline from LiteLLM. Review the changes to `internal/pricing/snapshot.json`, run `just build`, and commit the snapshot before bumping the version. Runtime pricing updates only change the archive.

### `go install` (API-only variant)

A plain `go build ./...` or `go install` cannot run the SPA build, so
it deliberately produces the **API-only variant**: `/api/v1`,
`ccpeek query`, and `ccpeek mcp` work normally, the server logs a
warning at startup, and `/` explains what is missing instead of
rendering a blank page. Use it for headless/agent-only setups; use any
other installation method for the web UI.

### Pre-built binaries

Download from [GitHub Releases](https://github.com/ahmedelgabri/ccpeek/releases).
Archives include shell completions and man pages.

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

The server reads each agent's data from its default root (for Claude Code,
`~/.claude`), writes an index to `$XDG_DATA_HOME/ccpeek/ccpeek2.db`, and
serves the web UI at `http://localhost:3000`.

The port binds immediately; indexing runs behind it with progress on
stderr, and the UI fills in live as data lands (`/api/v1/ready` answers
200 once the first pass completes). After the first full build,
unchanged files are skipped via a size+mtime check without re-reading
them, so warm startups stay fast even on multi-GB histories.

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

v2.1 keeps the current archive and API. It adds verified backup and restore commands, non-destructive rebuilds, durable recovery after interrupted indexing, and scan-coverage status.

```sh
ccpeek backup /safe/location/archive-backup.db
ccpeek restore /safe/location/archive-backup.db --index-file /path/to/restored.db
ccpeek query archive-status --no-index
```

Restore only writes to a new path. Backups contain plaintext history and may contain credentials. See [archive maintenance](docs/archive-maintenance.md) for upgrade, retention, concurrency and coverage details.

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

### Subcommands

#### `ccpeek scan`

Scan indexed data for leaked secrets, API keys, tokens, and passwords. Uses
gitleaks detection rules (150+ patterns). Results are stored in the database
and viewable in the web UI at `/scan`. The index refreshes incrementally
before the scan so newly written history is covered (`--no-index` opts out).

```sh
ccpeek scan
```

Scanning includes stored messages, tool inputs, full stored results and artifacts. Rules changes invalidate prior scan state, and automatic scanning catches up after `--skip-scan` even when no source files changed. A completed scan does not cover unreadable, unsupported, omitted or truncated source content. The scan page and `archive-status` report this limit.

#### `ccpeek export commands`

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

#### `ccpeek pricing`

Estimated cost comes from LiteLLM's price list. Every release has a copy built in, and ccpeek keeps a newer one in the archive:

```sh
ccpeek pricing update   # download the current prices now
ccpeek pricing reset    # drop the downloaded prices, use the built-in ones
ccpeek query pricing    # which prices are in use, and when they were checked
```

The process that indexes on file changes (`--watch`, `mcp`, `tui`) also checks once a day. It stores the list only when a price changed, and every running ccpeek process switches to the new prices without a restart. Models LiteLLM no longer lists keep their last price, so older sessions stay priced. Turn the daily check off with `--no-pricing-refresh` or `CCPEEK_NO_PRICING_REFRESH=1`; `ccpeek pricing update` still works.

## What it indexes

- **Projects** - Browse all sessions or select a workspace, with filters for agent, model, date, title and subagents
- **Artifacts** - Plans, todos, tasks, shell snapshots, paste cache, usage
  data, memories, and file history, linked to their sessions
- **Commands** - Shell commands extracted from sessions
- **Usage** - Token/cost rollups by day, model, workspace, and agent
- **Secret Scan** - Detects leaked secrets across all indexed data

### Trace and replay

**Overview → Overall** opens on the latest year in the archive. Change the year to browse earlier activity without filtering the all-time totals or recent sessions. Each heatmap cell counts sessions by the UTC date of their last update. Select a populated day on the web to open those sessions in Projects.

**Overview → By hour** shows seven UTC days ending on the last recorded message by default. Choose a week, then select an hour, day or the whole week to open matching sessions. The grid counts timestamped transcript entries, not session updates. Session rows show full-session totals.

**Projects** starts with **All projects** selected. Each session shows its message count above tokens and cost. The agent and workspace sit below the title in regular rows. Use **Hide project sidebar** or **Show project sidebar** on desktop. The browser remembers this setting. On small screens, **Choose project** opens a searchable drawer. Switching projects keeps the session filters. Project totals cover the entire workspace, not just the filtered rows.

Projects and Compare place up to 20 recent calls within the recorded session span. If any timestamp is missing or outside that span, the strip shows call order instead. Open **Trace** to inspect the full sequence. Use the slider or **Play calls** to move through calls, and select the message number to open the corresponding transcript entry. The spacing represents call order, not elapsed time. The inspector shows result excerpts and durations when the archive has them. In Transcript, select a prompt to see its recorded edits and failures under **In this turn**. **Next failed call** opens the next recorded failure in the loaded messages. Expand a tool call to see its details directly below it. File reads show recorded output, not the current contents of the file.

**Replay** adds prompt and reply previews between the calls. Playback starts at one event every 1.5 seconds. On the web, use `[` and `]` to step, Space to play or pause, `+` to change speed and `0` to rewind. Links between Replay, Trace and Files keep the selected call. Use **Next failure** to inspect a recorded error, or **Files → Change history** to step through edit and write attempts across all paths. Select a path to inspect only that file. The diff shows recorded excerpts, not a reconstruction of the file. On the web, switch between unified and split diffs. Line numbers refer to the excerpts. Nearby commands show what ran before or after a change, not whether the change fixed a problem.

**Active now** pins matching sessions updated in the last two minutes at the top of Projects. A mint dot marks each session and its project. It indicates recent recorded activity, not whether an agent process is running. Select **Preview activity** to follow the newest matching session or inspect one session’s last message and recent calls. Projects lists workspaces even if the agent provided no usage data.

**Cmd+K** (Ctrl+K on Windows and Linux) opens the page picker. Choose **Search history** to search the same sources as Find. The palette shows up to 30 matches. Command and file hits open the exact call in Trace. Choose **View all results** or press Cmd+Enter (Ctrl+Enter) in the search box to open Find with the same query, agent, project and category.

**Find** interleaves messages and artifacts by text relevance with literal command and path matches by recency. Each category shows its full count and up to 100 matches. The same turn can contain several matches. The preview shows nearby prompt context and recorded tool excerpts where available.

**Commands** groups exact matches by frequency across the filtered history. Select a command to see its runs and open an individual call in Trace or Replay. **Show all runs** switches to chronological history. Exports always include individual runs. A recorded tool error is not necessarily a failed test. **Insights → Errors** lets you select a class and UTC day before loading the latest 100 matching occurrences.

### Agent capability matrix

| Agent       | Status            | Messages | Usage/cost | Tool calls | Notes                                                                                                                                 |
| ----------- | ----------------- | -------- | ---------- | ---------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| Claude Code | supported         | ✓        | ✓          | ✓          | Sessions, all sidecar artifacts, prompt history, incremental tail parsing                                                             |
| Pi          | supported         | ✓        | ✓          | ✓          | Documented session format; forks/branches; reported costs                                                                             |
| Codex CLI   | supported         | ✓        | ✓          | ✓          | Rollout JSONL; cumulative token counts; current `exec_command`/`shell_command` and older command arrays                               |
| OpenCode    | supported formats | ✓        | ✓          | ✓          | Native SQLite with WAL, and legacy JSON with separate part directories; tested with generated format fixtures                         |
| Cursor      | **experimental**  | ✓        | ✓          | —          | Schema derived from fixtures, not yet validated against a real `store.db`; no tool extraction. Expect gaps until real-data validation |

Markdown images do not load automatically. HTML reports are static, sandboxed previews with scripts and external resources blocked, including on direct navigation. Original report content remains available through the artifact JSON API. Interactive charts may not work in the preview.

## Live updates

Every write to the archive also records what it changed in a change feed: which session, and for a growing session which transcript messages. Open web pages refresh only what changed, and an open transcript shows new messages as the agent writes them. The feed lives in the archive, so a page sees changes indexed by any ccpeek process.

Only one process re-indexes an archive on file changes. `ccpeek --watch`, `ccpeek mcp` and `ccpeek tui` share a lock: the first one indexes, the others follow its changes, and one of them takes over when it exits.

## Terminal view (experimental)

```sh
ccpeek tui
```

The terminal view is experimental: its keys, layout and graphics may change between releases.

The terminal uses the same archive, change feed and colour palette as the web UI. It follows the terminal’s light or dark background.

| Key                                                     | Action                                                                                              |
| ------------------------------------------------------- | --------------------------------------------------------------------------------------------------- |
| `1`–`8`                                                 | Overview, Projects, Usage, Insights, Commands, Artifacts, Scan, Compare                             |
| `P`, `F`, `tab`                                         | Projects, Find, cycle through all pages                                                             |
| `j` `k`, `ctrl+d` `ctrl+u`, `ctrl+f` `ctrl+b`, `gg` `G` | Move or scroll (arrows, page keys and home/end work too)                                            |
| `enter`, `esc`                                          | Open the selected item, go back                                                                     |
| `←` `→` or `[` `]`, `0`                                 | Overall: previous or next recorded year, latest year                                                |
| `d`, `[` `]`, `h` `l`, `enter` `D` `W`                  | Overview: hourly view, week, occupied hour, open matching hour/day/week                             |
| `n` `N`, `t`                                            | Overview: select a recent session and open its Trace                                                |
| `b`, `i`, `f`, `A`                                      | Projects: toggle the wide sidebar, toggle activity preview, follow newest, open project artifacts   |
| `n` `N`, `enter`                                        | Usage: select a row and open matching sessions                                                      |
| `h` `l`                                                 | Switch tabs (session page, Insights) or grouping (Usage)                                            |
| `p`                                                     | Projects: choose a project with `j/k` or search with `/`, then press `enter`                        |
| `t`                                                     | Projects or session page: open the tool trace                                                       |
| `p`, `[` `]`                                            | Transcript: open Replay, jump to the previous or next prompt                                        |
| `j` `k`, `space`, `+`, `n`, `enter`, `o`                | Trace or Replay: step, play or pause, change speed, next failure, inspect, open message             |
| `n` `N`, `i`, `esc`                                     | Transcript: select a visible call, inspect it, return to the same position                          |
| `=`                                                     | Trace: open the next identical command when the inspected call shows a repeat                       |
| `[` `]`                                                 | Trace: switch tracks. Context: jump between requests after compaction                               |
| `z`, `c`                                                | Subagents: fold a branch. Files: inspect the selected file history, switch to or from all changes   |
| `b`, `u`, `t`                                           | Commands: switch between grouped and chronological lists, toggle exact runs, open the selected call |
| `p`, `[` `]`, `s`                                       | Artifacts: preview, select a linked session in detail, open that session                            |
| `c` `C`, `e`                                            | Insights: select an error cell, inspect occurrences                                                 |
| `p`, `h` `l`, `t`                                       | Find: filter by project, change category, open a matching call                                      |
| `a` `b`                                                 | Compare: open the first or second session’s trace                                                   |
| `f`                                                     | Transcript: toggle following new messages (`G` also resumes it)                                     |
| `a` `m` `d` `k` `/` `s` `c` `x`                         | Filters: agent, model, date range, artifact kind, text, subagents, compact rows, clear              |
| `v`                                                     | Projects: pick two sessions to compare (`w` swaps them)                                             |
| `i`, `t`                                                | Scan: ignore or restore a finding, show active or all                                               |
| `r`, `q`                                                | Reload, quit                                                                                        |

In terminals that support the Kitty graphics protocol (Kitty, Ghostty, Rex and others), charts are images; elsewhere they are drawn with text in the same colours. Set `CCPEEK_GRAPHICS=text` or `CCPEEK_GRAPHICS=kitty` to skip detection. Under tmux, images need `set -g allow-passthrough on`.

## Agent-facing surface

Every read is available three ways — `ccpeek query` (JSON on the
command line), `/api/v1` (HTTP), and `ccpeek mcp` (MCP over stdio) —
generated from one shared definition, so the surfaces never drift.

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

Agent data roots resolve as: explicit config > the agent's own env
override (`CLAUDE_CONFIG_DIR`, `PI_CODING_AGENT_DIR`, `CODEX_HOME`,
`OPENCODE_DATA_DIR`, `ANTIGRAVITY_DATA_DIR`; Cursor has none, so ccpeek honors
`CCPEEK_CURSOR_DIR`) > platform defaults.

## Development

Use [Nix](https://nixos.org/) with `nix develop` for a complete dev environment,
or install Go 1.26+, Node.js, pnpm, and [just](https://github.com/casey/just) manually.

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

## FAQ

### I used ccpeek before — what happens to my old (v1) data?

CCPeek is a session-centric, multi-agent rewrite of the original
single-agent tool, and it upgrades automatically on first run — no
steps, no flags. It ingests your detected agent roots into a new index
(`ccpeek2.db`, written alongside the old `ccpeek.db`) and imports the
v1-only data that cannot be re-derived from source files: sessions
whose sources were deleted, and your scan-ignore flags. The v1 database
is opened read-only and never modified, so rolling back is just running
the old version.

### Do my old bookmarks and URLs still work?

Yes. Every legacy URL (`/projects/…`, `/plans/`, `/commands/`, session
bookmarks, the `/v2/` preview mount) permanently redirects to its
session-centric equivalent.

### Where is the database stored, and what is `--data-file`?

The index lives at `$XDG_DATA_HOME/ccpeek/ccpeek2.db`. Use `--index-file` to select an existing or new archive directly. `--data-file` names the legacy database path and derives the current index as a sibling, mapping `ccpeek.db` to `ccpeek2.db` and `x.db` to `x.v2.db`. A legacy file at that path is imported once, read-only. Do not point `--data-file` at a current index.

### Why is `--watch-interval` ignored?

It is accepted for backward compatibility only. `--watch` uses filesystem notifications and periodic rescans. On macOS it uses bounded per-file watches and adaptive polling rather than opening a descriptor for every historical file.
