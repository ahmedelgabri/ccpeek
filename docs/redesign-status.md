# Trace redesign

Implemented the 17 Trace views in the web app and terminal. Ready for review.

## Review guide

| View | Web | Terminal |
| --- | --- | --- |
| Overview | `/` — recent activity strips and links to the archive | `1`, then `enter` for the latest trace |
| Live | `/live` — follow newest or select a session to inspect its latest message and calls | `L`, then `j/k` to select, `f` to follow newest, `t` for trace |
| Subagents | Session → Subagents — select a branch, inspect its calls and open nested branches | `h/l` to Subagents, `j/k` to select, `enter` to descend, `esc` to return |
| Context | Session → Context — choose a request, inspect token counts or jump to the peak | `j/k` selects requests, `enter` opens the message |
| Projects | `/workspaces` — filter canonical paths, inspect usage and open filtered sessions | `P`, then `enter` |
| Commands | `/commands` — group exact matches and open an individual run in Trace | `5`, then `u` for runs of the selected command |
| Artifacts | `/artifacts` — preview in place or open the full document | `6`, then `p` to preview, `enter` to open |
| Replay | Session → Replay — step through prompts, replies and calls, rewind or expand tracks | `p` in a session, `space` to play or pause, `[` and `]` to step, `0` to rewind, `+` to change speed without pausing |
| Sessions | `/sessions` — activity strips, compact rows and separate transcript and trace links | `2`, then `enter` or `t` |
| Trace | Session → Trace — click a track to seek or press `Enter` to cycle through calls of that kind. Inspect failures, results, durations and diffs | `t`, then `j/k`, `n` for next failure, `enter` to inspect, `o` for transcript |
| Transcript | Session → Transcript — nearby prompts with call and failure counts for loaded messages, prompt selector, search and anchors | `[` and `]` for prompts, `G` to resume following |
| Files | Session → Files — grouped files or chronological edit and write attempts | `c` switches modes, `enter` inspects |
| Compare | `/compare` — paired metric bars, deltas and links to both traces | `v` on two sessions, `w` to swap, `a/b` to inspect |
| Usage | `/usage` — reported and estimated cost, unpriced indicators, timeline and tables | `3`, then `h/l` to change grouping |
| Insights | `/insights` — filter recent errors by class and open source events | `4`, then `e` on a tab with events, `enter` for the source |
| Search | `/find` — message and artifact text, literal command and path search, match previews | `F`, type and press `enter`, `h/l` changes scope |
| Scan | `/scan` — redacted finding inspector, source links, ignore/restore and bulk actions by rule | `7`, `i` to ignore or restore, `t` for active/all, `enter` for source |

## Data and scope

- Live shows the latest 40 indexed sessions, including subagents. It does not infer that a process is running. Projects uses workspace membership, not usage rollups, so sessions without usage records remain discoverable.
- Session strips show the last 20 tool kinds. Trace and Replay use recorded order, not elapsed time. Playback advances at 1.5 seconds per event at 1×. The inspector fetches details on demand. A missing duration is distinct from a recorded zero.
- Replay uses short turn previews. Transcript is the source for full messages. The web prompt navigator covers loaded pages. Subagent navigation shows one generation at a time, with totals across descendants.
- File history shows recorded tool attempts, not a reconstruction of disk state. The terminal shows old/new excerpts rather than a full side-by-side diff. A failed call does not imply a failed test or a later successful retry.
- Command grouping covers loaded runs, not the full export. Find returns up to 100 matches per scope. Files searches recorded paths, not file contents. The error-class filter applies to the latest 100 matching events.
- The shared query surface adds `projects`, `replay`, optional session `activity`, search scopes and a project filter. Existing session URLs still open the transcript by default.

## Verification

- Passed `go test ./...`, `go test -tags withui ./internal/webui/...`, `go vet ./...`, `pnpm -C ui exec tsc --noEmit` and the production Vite build.
- All 86 Playwright tests passed against the embedded UI and fixture archive. Coverage includes live updates, deep links, paged loading, failure inspection, workspaces without usage, track navigation, prompt activity, phone session titles and selected tabs. Checked layouts at 390, 768, 1024, 1280, 1366 and 1440 pixels.
- TUI tests check that a 60×16 terminal shows the active tab, request details and playback status even with long results. They also cover speed changes with a pending timer, archive navigation at 24, 60 and 120 columns, replay, branch navigation, prompt and request jumps, file inspection, comparison, event sources and scan ignore/restore. Browser fixture data did not include active scan findings; the terminal scan test indexes and scans a temporary fixture.
- `pnpm exec oxlint --type-aware --type-check` still reports the pre-existing `no-unmodified-loop-condition` warning at `ui/src/pages/session/useSessionData.ts:160`. That file is unchanged.
