# Live updates and TUI — plan and status

## Status

In progress. Changes 1–4 are done locally: feed table and recording, `Feed`/`Follow` with the `feed` op, SSE + SPA live updates with the live tail, the watch lease (`serve --watch`, `ccpeek mcp` and `ccpeek tui` share one indexer), `ccpeek tui` with text charts, and Kitty graphics for the cost chart (Rex answers the graphics query; the image itself still needs a visual check in Kitty, Ghostty, Rex and tmux). Parts 1 and 2 are built locally; nothing is pushed. In progress: part 3, the TUI redesign to match the web UI. Phases 1a, 1b and 2 are done locally: every web page has its TUI counterpart. Nothing is pushed.

## Decisions

| Topic                   | Decision                                                                        |
| ----------------------- | ------------------------------------------------------------------------------- |
| Where the feed lives    | In SQLite (`changes` table), so every process can follow it                     |
| Old `changed` SSE event | Dropped, no compatibility period; SPA switches in the same change               |
| `changes` retention     | Last 10,000 rows                                                                |
| TUI command             | `ccpeek tui`                                                                    |
| TUI indexing            | Reuse a running indexer if one exists, otherwise index; via a watch lease (2.1) |
| TUI v1 scope            | Live monitoring only (2.3)                                                      |

## Goal

1. **Live updates** — one change feed, stored in the archive, that says _what_ changed. The web UI uses it for targeted refreshes and a real live tail. Any process can follow it.
2. **TUI** — a terminal client that follows the same feed and uses the same `internal/query` service. Charts use the Kitty graphics protocol, with a text fallback.

Part 1 does not depend on part 2. Part 2 depends on part 1, except for the Kitty spike, which can run at any time.

## Today

| Area              | Current behaviour                                                                                                      | Where                                                   |
| ----------------- | ---------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------- |
| Signal            | `Broadcaster.Notify()` sends `event: changed` with only a timestamp                                                    | `internal/api/events.go`                                |
| Producers         | Ingest progress (at most once every 2 s), ready, bootstrap, scan, watch passes                                         | `internal/cmd/root.go:230-370`                          |
| SPA               | Groups events into one refresh every 5 s, then refetches **every active query**                                        | `ui/src/main.tsx:27-37`                                 |
| Ingest            | Each source file is one `Writer` transaction. `Writer` already tracks touched sessions (`dirtySessions`)               | `internal/db/write.go`, `internal/db/dirty.go`          |
| Existing counters | `meta.archive_generation` goes up on each commit. `dirty_sessions` is cleared by rollups, so it cannot serve as a feed | `internal/db/write.go:61`, `internal/db/rollups.go:305` |

## Part 1 — Live updates

### 1.1 Schema: a `changes` table (migration v24 → v25)

```sql
CREATE TABLE changes (
  id          INTEGER PRIMARY KEY AUTOINCREMENT, -- AUTOINCREMENT: ids never reused after trim, so cursors stay valid
  at          TEXT NOT NULL,                     -- RFC3339 UTC
  kind        TEXT NOT NULL,                     -- see below
  agent       TEXT,                              -- session kinds only
  external_id TEXT,                              -- session kinds only; stored by value so removals still resolve
  from_seq    INTEGER,                           -- session.tail only
  to_seq      INTEGER
);
```

| kind             | Written when                                                                                                                                            | Consumers refresh                                             |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------- |
| `session.tail`   | Only the transcript from `from_seq` onward changed: new messages, plus late tool results or usage on recent messages. Nothing before `from_seq` changed | That session's views; the live tail refetches from `from_seq` |
| `session.update` | Full reparse, metadata/usage change, relation or artifact link change                                                                                   | All views for that session                                    |
| `session.remove` | `PruneMissingSources` deleted it                                                                                                                        | Leave or close the session view; refresh lists                |
| `aggregates`     | Rollups/reconcile finished after a run that changed data                                                                                                | Usage, overview, insights, lists                              |
| `scan`           | Scan pass wrote findings, or a user ignore/unignore                                                                                                     | Scan views, the session's finding badges                      |

- The table is an in-place migration, following the archive rule. Add it to `initialSchema` and to `migrations` (`internal/db/schema.go`, `schemaVersion` 24 → 25).
- The feed is not archive data, so trimming it is fine. Add `TrimChanges(keep)` next to `TrimRuns` at the end of `Runner.Run` (`internal/ingest/ingest.go`). Keep the last 10,000 rows (about 1 MB). A client more than 10k changes behind gets a `reset`.

### 1.2 Write changes in the same transaction as the data

- `Writer` records changes per session as it writes. Messages, tool calls, events, late tool results (`UPDATE … RETURNING message_seq`) and usage moves record the seq they touched; the lowest one becomes `from_seq`. `UpsertSession`, `ClearSessionChildren`, resolved relations and artifact links mark the session "update". A tracked session that no longer exists at commit is a `session.remove`. Why `tail` and not `append`: a tail parse often delivers the result for a tool call on an _earlier_ message, so "only new seqs" would leave stale results on screen.
- `Writer.Commit()` inserts one row per touched session before `tx.Commit()`, next to the existing `archive_generation` bump. A rollback writes nothing. Readers never see a change without its data, or data without its change.
- Other writers each add one row in their own transaction:
  - `PruneMissingSources`: `session.remove` per session.
  - reconcile/rollups: one `aggregates` row.
  - secret scan pass and `user_annotations` writes: one `scan` row.
  - v1 import and `--rebuild`: these go through `Writer`, so they produce per-session rows like normal ingest. The reader handles the volume (1.3).

### 1.3 Go feed API (`internal/query/feed.go`, `internal/db/commits.go`)

```go
// query.Service
func (s *Service) Feed(ctx, FeedFilter{After, Latest, Limit}) (Feed, error) // one page, oldest first
func (s *Service) FeedHead(ctx) (int64, error)                                // cursor for a new follower
func (s *Service) Follow(ctx, after int64, fn func(Feed) error) error         // blocks until ctx ends

type Feed struct { Changes []FeedChange; Last int64; More, Reset bool }
```

- **How a reader detects commits.** Each `Store` runs **one** commit watcher (`Store.SubscribeCommits`) on its own dedicated connection. It polls `PRAGMA data_version` every 250 ms. `data_version` is per connection and changes when any _other_ connection commits, in this process or another one. One mechanism therefore serves `serve`, a standalone TUI and `ccpeek query feed --follow`. Followers share the watcher instead of each pinning a connection: the read pool holds only 4, so 4 open browser tabs would otherwise block every read.
- On each signal, `Follow` reads `Feed(After: cursor, Limit: 500)`.
- **Reset** (`Last` = newest id, no changes) when: the cursor is older than the oldest retained row (trimmed), the cursor is past the newest id ever issued (archive restored or replaced), or a batch has more than 500 changes (first index, rebuild, v1 import). Consumers then refetch everything, which is what happens on every event today.
- No separate `internal/live` package: `Follow` lives in `internal/query`, the service every transport already uses.

### 1.4 Expose the feed as the `feed` op

The registry already has an op called `changes` (file churn), so the feed op is called `feed`. Params: `after` (omit for the newest changes) and `limit` (default 100, max 1000). CLI, `GET /api/v1/feed` and MCP get it from the shared registry, and the parity/contract tests cover it. `Op.Follow` is an optional streaming hook; the CLI adds `--follow` (NDJSON, one envelope per line) to any op that has it. Agents can run `ccpeek query feed --follow` to watch history live. An empty page is never "no matches" (exit 0), because it still carries the cursor.

### 1.5 SSE: replace the event format

`/api/v1/events` (`internal/api/events.go`):

| Event     | Data                                        | Source                                               |
| --------- | ------------------------------------------- | ---------------------------------------------------- |
| `changes` | `{"changes":[…],"last":N}`, SSE `id: N`     | `Service.Follow`                                     |
| `reset`   | `{"last":N}`, SSE `id: N`                   | `Service.Follow`                                     |
| `status`  | `{"ready":bool,"bootstrap":…,"progress":…}` | In-process (this is process state, not archive data) |

- Read `Last-Event-ID` on connect. The browser's `EventSource` sends it automatically on reconnect, so the client resumes without losing events.
- Remove `event: changed`. `Broadcaster` gets smaller and carries only `status`. The `events.Notify()` calls in `root.go` become `status` publishes, or are removed where a data change now covers them.

### 1.6 SPA

1. **Query-key factory** (`ui/src/keys.ts`). All keys come from one module, and every session-scoped key starts with `["session", agent, id, …]`. This covers transcript, toolchips, tooldetail, toolscript, sessionContext, sessionEvents and session. One `invalidateQueries({queryKey: ["session", agent, id]})` then hits all of them. Aggregate keys (usage, stats, insights, effort, eventStats, toolStats, changes, blocks, sessions lists) get an `["agg", …]` prefix. This touches every file that defines a key (listed in the `queryKey` grep). The change is mechanical.
2. **Event handler** (replaces `main.tsx:27-37`):
   - `session.update` / `session.remove`: invalidate that session's prefix and the session lists. Throttle to at most one every 250 ms.
   - `session.tail`: as above, except for the open transcript (next item).
   - `aggregates`: invalidate `["agg"]`. Group these events together (about 2 s), because charts are expensive.
   - `scan`: invalidate `["scan"]` and that session's prefix.
   - `reset`: invalidate all active queries (today's behaviour).
3. **Live tail** (`useTranscriptWindow`, `ui/src/pages/session/useSessionData.ts`):
   - If the reader is at the bottom, fetch from `min(from_seq, lastLoadedSeq+1)` and replace the loaded tail from that seq with `setQueryData`. Do not refetch the whole infinite query.
   - Otherwise show a "N new messages" pill that jumps to the end.
4. **Status.** Views that read progress or readiness use the `status` event.

### 1.7 Tests (part 1)

| Layer            | Test                                                                                                                                                                                                                                                                                    |
| ---------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `db`             | `Commit` writes the right kind and seq range for tail vs update vs remove. Rollback writes nothing. Ids are not reused after trim. v24 → v25 migration works in place on a real archive (same pattern as the existing migration tests).                                                 |
| `live`           | `Follow` sees a commit made by a **second process** on the same file. Reset when the cursor is too old and when a batch is too big.                                                                                                                                                     |
| `ops`/`api`      | `changes` contract and parity across CLI/API/MCP. SSE resumes from `Last-Event-ID`. SSE sends `reset` for a cursor that is too old.                                                                                                                                                     |
| e2e (Playwright) | Open a session, append a line to its source file, and check that the message appears without a reload. The e2e server points at `testdata/` (`playwright-go.config.ts`), so this test must copy the fixture to a temp root and run with `--watch`. The shared fixtures must not change. |

### 1.8 Expected latency after part 1

Each step's delay: file write → watcher (fsnotify on Linux; on macOS, a kqueue watch for files changed in the last 24 h, plus a 2 s poll while files are changing; `internal/ingest/watch.go`) → commit → `data_version` poll (≤ 250 ms) → SSE → targeted refetch. Today the client wait alone is 5 s. After the change, I expect under 1 s for an active session on macOS. Measure it; do not assume it.

### 1.9 Docs

Update `docs/v2-plan.md` §5.5, `ccpeek docs --agents` (the new `feed` op), and the skill file.

## Part 2 — TUI

### 2.0 Kitty spike (can start now, in parallel with part 1)

Write a throwaway program of about 30 lines. It uploads a PNG as a virtual placement (`a=T,U=1,i=<id>`), prints a `U+10EEEE` placeholder grid, then sends a new image with the same id to check in-place updates. Run it in Kitty, Ghostty, **Rex**, and tmux (`allow-passthrough on`, upload wrapped in DCS passthrough). The result decides whether Kitty graphics are the main path or an extra.

### 2.1 Command and process model

- Subcommand `ccpeek tui`.
- It opens the archive like `ccpeek query` does and uses `internal/query` directly. No HTTP server.
- It follows `Service.Follow`, the same feed the SSE endpoint uses.

**Watch lease: index only when nobody else is indexing**

- A second lock file, `<archive>.watch.lock`, is held for the whole life of a watch loop. Reuse `lockPath`/`tryFileLock` from `internal/db/lock.go`.
- `serve --watch` and `tui` both try the lease without blocking:
  - Lease acquired: run `Runner.Watch`.
  - Lease held by another process: follow the feed only, and retry the lease about every 5 s. When the indexer exits, one follower takes over.
- `flock`/`LockFileEx` release on process death, so a crash never leaves a stale lease.
- This works because the SSE stream is now read from the database (part 1). A `serve` that does not hold the lease still streams live changes.
- The startup pass is unchanged. `LockMaintenance` already serializes passes across processes, and a pass over an archive that is already current only checks file sizes and times.
- The TUI status line shows which role the process has (indexing or following).
- Tests: two real processes on one archive. Only one runs a watch loop. Kill the indexer, and the follower takes over within the retry interval.

### 2.2 Stack

- Bubble Tea, bubbles and lipgloss. lipgloss is already an indirect dependency at v0.5.0; the direct version will move it forward.
- New Go dependencies need a refresh of `vendorHash` in `flake.nix:76`.

### 2.3 Views (first version: live monitoring)

| View            | Content                                                                    | Live behaviour            |
| --------------- | -------------------------------------------------------------------------- | ------------------------- |
| Active sessions | Sessions with recent changes: agent, project, model, cost, last activity   | `session.*` changes       |
| Session tail    | Transcript that follows new messages: role, tool calls, short tool results | `session.tail` seq ranges |
| Cost meter      | Today, current 5 h block, burn rate; cost timeline chart                   | `aggregates`              |

Web UI parity (insights, scan, artifacts, compare) is out of scope for the first version.

### 2.4 Graphics layer (`internal/tui/kitty` or similar)

- **Detection:** send `a=q`, then a DA1 request. If the DA1 reply comes first, there is no Kitty support. An env/flag override forces it on or off.
- **Placement:** use Unicode placeholders only. Bubble Tea then treats images as normal text, so layout, diffing, scrolling and borders keep working.
- **Updates:** re-upload with the same `i=<id>` and leave the placeholders unchanged. Limit to 1–2 frames per second.
- **Size:** cell pixel size from `TIOCGWINSZ` (`ws_xpixel`/`ws_ypixel`), with `CSI 16 t` as fallback. Redraw on resize.
- **tmux:** wrap uploads in DCS passthrough when `$TMUX` is set.
- **Cleanup:** delete images on exit (`a=d`).

### 2.5 Charts

- Draw the plot area with Go's standard `image` package. Put axis labels, legends and values in text cells, so the code needs no font rendering.
- Start with the cost timeline (stacked bars by model) and the context chart.
- Fallback for terminals without Kitty: braille/block-character versions of the same series, using the same data function.

### 2.6 Tests (part 2)

- `teatest` golden tests for the text views, fed by a real archive built from `testdata/`.
- Kitty layer: protocol-level tests that check the exact escape bytes for upload, placeholder grid, replace and delete. No pixel comparison.
- Chart rasterizer: check a few pixels at known coordinates for a known series (bar heights, colours). No full-image goldens.

## Delivery (jj changes / PRs)

| #   | Change                                                                                                             | Depends on |
| --- | ------------------------------------------------------------------------------------------------------------------ | ---------- |
| 1   | `changes` table + migration, `Writer` recording, trim, other writers                                               | —          |
| 2   | `Feed`/`Follow` in `internal/query` + shared commit watcher + `feed` op (CLI/API/MCP)                              | 1          |
| 3   | SSE switch + SPA key factory + targeted invalidation + live tail + e2e test (one PR, because `changed` is removed) | 2          |
| S   | Kitty spike (throwaway, not merged)                                                                                | —          |
| 4a  | Watch lease, used by `serve --watch` (and later by `tui`)                                                          | 2          |
| 4   | TUI skeleton: `ccpeek tui`, Bubble Tea app, three views, text-only charts, uses the lease                          | 2, 4a      |
| 5   | Kitty graphics layer + raster charts                                                                               | 4, S       |
| 6   | Docs (§5.5, `docs --agents`, skill)                                                                                | 3, 5       |

## Risks

- **Polling cost:** about 4 `data_version` reads per second per follower. This should be negligible, but measure it under ingest load.
- **Volume:** initial index, rebuild and v1 import write one row per session. The ~500-row reset threshold protects clients. Check the effect on ingest time with the existing benchmarks.
- **Invalidation rules spread out:** the key factory keeps every rule in one module, and each kind maps to one function.
- **Terminal support:** Rex support for Kitty graphics is unknown until the spike runs.

## Open questions

None right now.

## Part 3 — TUI redesign to match the web UI

The first TUI (part 2) was a functional monitor with no design: no headers, no colour, and multi-line titles broke the session table. Part 3 rebuilds the screens after the web UI. The data plumbing from part 2 stays: `query.Service`, `tui.Follow`, the watch lease, the tail merge.

### Building blocks

- **Theme** (`internal/tui/theme`): generated from the `--color-*: light-dark(light, dark)` tokens in `ui/src/styles.css` by `go generate`. A test re-parses the CSS and fails when the generated file is stale. Dark or light follows the terminal background. True colour, with lipgloss falling back to 256 colours.
- **Components** (`internal/tui/ui`): page header, panel (rounded border in `edge`, microlabel header), stat tile with sparkline, agent dot and chip, kind bars, money/token/count/path formatters ported from `ui/src/api.ts` and `ui/src/time.ts`. Titles are reduced to their first line.
- **Charts**: sparklines, the 52-week heatmap, cost timelines and the context chart draw as Kitty images where supported, with text versions (block and eighth characters in the same colours) elsewhere. Horizontal kind bars stay text in both modes; eighth blocks already draw them crisply.
- **Image uploads** ride in the first screen line, which is always rendered. A chart whose first row is scrolled off screen still gets its pixels, and the line only changes (so is only re-sent) when an image does.
- **Shell**: a sidebar with the pages, a scrollable page body, and the live feed driving each page's reloads.

### Phases

| Phase | Pages                                                                                                                  |
| ----- | ---------------------------------------------------------------------------------------------------------------------- |
| 1a    | Theme, components, image registry, shell, Overview. Stop for a design review.                                          |
| 1b    | Sessions (filters, grouped table), Session detail (transcript with live tail, tabs), Usage (cost timeline, breakdowns) |
| 2     | Insights, Commands, Artifacts, Scan, Compare                                                                           |
