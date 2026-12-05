# Runtime pricing: plan

## Status

Done: released in 2.5.0. See "As built" for where the build differs from the plan below.

## Decisions

| Question             | Decision                                                                                                     |
| -------------------- | ------------------------------------------------------------------------------------------------------------ |
| Where prices live    | In the archive (schema v26 row), with the built-in snapshot as fallback                                      |
| When ccpeek fetches  | Automatic refresh plus explicit `ccpeek pricing update`, with an opt-out                                     |
| Live reload          | Yes: the lease holder fetches, writes and rebuilds once; every running process reloads the table into memory |
| Plan and status file | `docs/pricing-plan.md` (this file)                                                                           |

## Goal

Get new model prices without a new ccpeek release. Today the only price source is `internal/pricing/snapshot.json`, embedded at build time (`pricing.Embedded()` in `internal/cmd/engine.go`). `pricing.go` and `docs/v2-plan.md` §5.3 both say a runtime refresh was parked until something needed it.

## What exists already

| Piece                          | Where                                                                                                                                             | Why it matters                                                                                                        |
| ------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| Fingerprint of the price table | `Table.Fingerprint()`, meta `pricing_rollup_fingerprint`                                                                                          | A different table makes `Reconcile` rebuild the cost rollups. No migration needed for that.                           |
| Two cost paths                 | Rollups (Usage, Overview, Insights) are stored. Session and block costs are computed at query time (`EvaluateCostAt` in `query.go`, `blocks.go`). | Both must use the same table, or the totals and the session costs disagree.                                           |
| Change feed                    | `changes` table, `SubscribeCommits`, SSE, TUI                                                                                                     | Gives every running process a way to learn that prices changed.                                                       |
| Pruning rules                  | `scripts/update-pricing.sh` (jq)                                                                                                                  | Keeps the cost fields only, keeps retired models at their last price, keeps `history.json`. The binary cannot run it. |
| Diagnostics                    | `ccpeek query pricing` (`PricingInfo`)                                                                                                            | Already shows source, fetch time, and whether rollups are current.                                                    |

## The problem a plain cache file has

The simple design is a `pricing.json` file next to the archive, loaded at startup. It breaks when more than one process is open (the normal case now: `serve --watch` plus `tui` or `mcp`):

1. `serve --watch` runs with the old table.
2. You run `ccpeek pricing update`, then open `ccpeek tui`. The TUI loads the new table, sees a new fingerprint, and rebuilds the rollups with the new prices.
3. The next file change makes `serve` reconcile. It sees the fingerprint of its old table, and rebuilds the rollups back to the old prices.

The rollups flip on every reconcile, and `serve` shows old session costs next to new totals until it restarts. Fixing that needs every process to agree on one table and to reload it while running. The archive and the change feed already give us both.

## Design

### Where the prices live

A new table in the archive, one row: the pruned snapshot JSON, its `fetched_at` and its source URL (schema v26, migrated in place). The built-in snapshot stays as the fallback.

The table in use is the newer of the two by `fetched_at`:

- No row, or the row is older than the built-in snapshot: use the built-in snapshot (a new release with newer prices wins without writing to the archive).
- The row is newer: use the row.

Every process of this version or later computes the same answer, so the rollups never flip between them. Older binaries (2.4.x and below) still use their built-in snapshot; that mismatch exists today between any two versions.

### Fetch and prune in Go

- Port the jq program to `pricing.Build(upstream, previous, history) ([]byte, error)`, with the same rules: cost fields only, the five tier thresholds, upstream wins for listed models, models missing upstream keep their previous price.
- The merge base for a runtime update is the table in use plus the built-in snapshot, so a retired model is never lost.
- `history.json` (the hand-kept dated price cards) stays built in. A runtime update replaces current prices only.
- `scripts/update-pricing.sh` becomes a call to the same Go code (`go run ./internal/pricing/gen`, like the theme generator), so the build and the runtime share one path. `just update-pricing` keeps working.
- Parity: before deleting the jq program, run both on the same upstream file and check the output is byte-identical.

### Commands

| Command                               | What it does                                                                                                                                                       |
| ------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `ccpeek pricing update`               | Downloads the LiteLLM file, prunes it, writes the archive row, records a `pricing` change, and rebuilds the rollups. Prints the models added, changed and removed. |
| `ccpeek pricing update --from <file>` | The same from a local file: offline machines, and tests with no network.                                                                                           |
| `ccpeek pricing reset`                | Deletes the archive row: back to the built-in snapshot. For a bad upstream file.                                                                                   |
| `ccpeek query pricing`                | Gains `origin: builtin \| archive`.                                                                                                                                |

Guards on the download: 60 s timeout, a size cap (64 MB; the file is about 5 MB), and a sanity check that the result keeps at least half the models of the table in use (an upstream file that lost most entries is refused, not stored).

### Live reload

- The price table moves behind a holder (`pricing.Source`, an atomic pointer) that the runner and the query service share. Each reconcile takes one table from it and uses only that one, so a rebuild never mixes prices.
- Every process reloads the holder when the feed carries a `pricing` change. The TUI and the SSE handler already follow the feed. `serve` and `mcp` get the same hook through the commit watcher.
- The SPA and the TUI treat `pricing` like `reset`: refetch everything, because session costs are cached per session.

### Network policy

The README promises that everything stays on this machine. A GET request sends no data, but it is new network traffic, so the README says so and the opt-out is easy to find.

- Automatic refresh is on by default. Only the process that holds the watch lease fetches, so one archive makes at most one request, however many `serve`, `mcp` and `tui` processes are open. It fetches when the archive row is older than 24 hours: at start and then once a day while it runs.
- A failed fetch (offline, timeout, refused file) logs one line and keeps the prices in use. It never blocks indexing or startup.
- Opt-out: `--no-pricing-refresh` on any command, or `CCPEEK_NO_PRICING_REFRESH=1` (for `mcp` registrations and scripts, which have no flags to edit). ccpeek has no config file, so there is no persistent setting beyond the env var.
- `ccpeek pricing update` always fetches, even with the opt-out set.
- Tests: unit tests and the e2e suite set the opt-out, so no test touches the network.

## As built

| Plan said                           | Built                                                                                                                                                                                                                                                                                                  | Why                                                                                                                                                                                                  |
| ----------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Store every download                | A download is stored only when it prices something differently (`Table.SameRates`). Every comparison records `pricing_checked_at`; the daily check runs when that is 24 hours old.                                                                                                                     | Storing an unchanged list would change the fingerprint and rebuild every rollup for nothing.                                                                                                         |
| Reload on the `pricing` feed change | Every long-lived process (serve, mcp, tui) runs `Runner.FollowPricing`: on each commit it compares the archive row's `fetched_at` with the table in use (one tiny query). Every reconcile does the same check first. The `pricing` change kind is for clients: the SPA and the TUI refetch everything. | The commit watcher already exists in every process, and a check at the start of reconcile closes the window in which a process could rebuild the rollups with a table another process just replaced. |
| Parity byte-identical with jq       | Parity on content: every model and rate matches after normalizing number formats. The Go output sorts model keys, so the next `just update-pricing` rewrites `snapshot.json` in sorted order once (a large but content-free diff).                                                                     | jq keeps upstream insertion order and literal number text; matching that byte for byte buys nothing.                                                                                                 |
| e2e with a saved 5 MB LiteLLM file  | Not added. Covered by ingest tests (update, unchanged update, refusal, reset, two processes, live reload, daily check) and a manual run of `ccpeek pricing update` and `--watch` against the real file on a temporary archive.                                                                         | A 5 MB fixture in the repo for one test.                                                                                                                                                             |
| `--refresh` flag naming             | `--no-pricing-refresh` (persistent flag) and `CCPEEK_NO_PRICING_REFRESH`. A failed check is logged once per failure streak.                                                                                                                                                                            | An offline laptop would otherwise log every hour.                                                                                                                                                    |

Known edge: an archive copy carries the `history.json` of the binary that wrote it. An older binary's daily check can write a copy without newer hand-kept cards; the next update by a newer binary compares history too and replaces it.

## Steps

Each step is one commit, and tests pass after each.

| #   | Step                                                                                              | Behaviour change                     |
| --- | ------------------------------------------------------------------------------------------------- | ------------------------------------ |
| 1   | Port the pruning to Go, switch the script, check parity with jq                                   | None                                 |
| 2   | Schema v26 pricing row, `pricing.Source` holder, "newer of the two" rule                          | None until a row exists              |
| 3   | `ccpeek pricing update / --from / reset`, `origin` in `query pricing`, rollup rebuild             | New commands                         |
| 4   | `pricing` feed kind, live reload in every process, SPA and TUI refetch                            | Running processes pick up new prices |
| 5   | Docs: README, AGENTS.md, `ccpeek docs`, §5.3 note in v2-plan.md                                   | —                                    |
| 6   | Automatic daily refresh in the lease holder, `--no-pricing-refresh` / `CCPEEK_NO_PRICING_REFRESH` | Network once a day, opt-out          |

Then bump the version to 2.5.0 as the last commit.

## Tests

- `Build`: a small upstream fixture with tiers, a retired model and a non-chat entry; plus the one-off parity check against jq.
- Precedence: built-in newer, row newer, no row.
- Update and reset: the rollups rebuild once, and a second process with the same binary does not rebuild them again (the flip described above).
- Live reload: a running service reports the new rates after another process runs `pricing update`, with no restart.
- Refused update: a file with too few models leaves the row and the rollups unchanged.
- e2e: `pricing update --from` with a saved copy of the real LiteLLM file, then the Usage page shows the new totals without a reload.
