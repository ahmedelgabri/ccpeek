# Design notes

Decisions the code cannot explain on its own. Rules that can be checked are tests, not prose here.

## The session is the hub

Every entity belongs to a session or links to sessions through an explicit link table. A project is a grouping over sessions' `cwd`, never a container, and paths are provenance (`source_path`) or session attributes, never join keys. The agents force this: Codex files sessions by date with no project directory, Cursor by an opaque workspace hash, Claude's `-` mangling of cwd cannot round-trip paths that contain `-`, and Claude's `cwd` can change mid-session. Only the session exists in every agent.

- Every entity carries `agent_id`; user state and cross-references attach by natural keys (agent slug + external ids), so they survive a re-parse.
- Derived data and user state live in separate tables: a rebuild may drop the first, never the second.

## The archive is not a cache

It keeps sessions whose source files are gone, imported v1 history and user annotations, none of which re-indexing could restore. Schema changes migrate in place (`internal/db/schema.go`); nothing wipes and rebuilds.

## Stack

- Go: one static binary (`CGO_ENABLED=0`), and gitleaks is a Go library. SQLite driver: `docs/adr/0001-sqlite-driver.md`.
- The UI is a React SPA embedded in the binary, talking only to `/api/v1`, so every question the UI answers is also answerable by the CLI, HTTP and MCP surfaces. Astro was rejected: its server rendering needs a JS runtime, and static output does not fit a live-query app.
- Markdown renders on the server (`internal/api/render.go`), the one hardened path for agent-written HTML.

## Non-goals

No cloud sync or multi-machine merge, no team server or auth, and never a write to an agent's data directory.

## Live updates

- The change feed lives in the archive, written in the same transaction as the data, so any process can follow any other process's writes and a follower never sees a change before its data.
- `session.tail` (not "append") because late tool results and usage land on earlier messages: the client swaps the suffix from `from_seq`.
- One process per archive re-indexes on file changes (an flock lease); the others follow its feed and take over when it exits.
- The old SSE `changed` event was dropped with no compatibility period: the SPA ships in the same binary as the server.

## Cost

- A cost is usage analytics, not an invoice. An agent-reported cost wins per usage record; otherwise tokens are priced at API list price. For subscriptions the value is an API-equivalent estimate, not a charge. Unpriced tokens stay visible, so a total with unpriced tokens is a lower bound, never a silent $0.
- Reasoning tokens are never added to output: Codex reports reasoning inside output, OpenCode beside it, and each adapter normalizes into output once.
- Missing cache rates are not guessed (ccusage's input×1.25 / ×0.1 fallback was considered and rejected): the tokens stay unpriced.
- Not modeled: batch, priority and regional modifiers; non-token charges (images, web search, server tools); negotiated price cards; subscription allowances. Historical prices exist only for the hand-kept cards in `internal/pricing/history.json`.
- Runtime prices: `docs/pricing-plan.md` until 2.5.0 ships.
