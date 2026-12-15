# CCPeek user guide

[Quick start](../README.md#quick-start) · [Search](#search) · [Trace and replay](#trace-and-replay) · [Terminal shortcuts](#terminal-shortcuts) · [Supported agents](#supported-agents) · [CLI reference](cli.md)

## Overview

**Overview → Overall** opens on the latest year in the archive. Change the year to browse earlier activity without filtering the all-time totals or recent sessions. Each heatmap cell counts sessions by the UTC date of their last update. Select a populated day on the web to open those sessions in Projects.

**Overview → By hour** shows seven UTC days ending on the last recorded message by default. Choose a week, then select an hour, day or the whole week to open matching sessions. The grid counts timestamped transcript entries, not session updates. Session rows show full-session totals.

## Projects

**Projects** starts with **All projects** selected. Each session shows its message count above tokens and cost. The agent and workspace sit below the title in regular rows. Use **Hide project sidebar** or **Show project sidebar** on desktop. The browser remembers this setting. On small screens, **Choose project** opens a searchable drawer. Switching projects keeps the session filters. Project totals cover the entire workspace, not just the filtered rows.

**Active now** pins matching sessions updated in the last two minutes at the top of Projects. A mint dot marks each session and its project. It indicates recent recorded activity, not whether an agent process is running. Select **Preview activity** to follow the newest matching session or inspect one session’s last message and recent calls. Projects lists workspaces even if the agent provided no usage data.

**Artifacts** include plans, todos, tasks, shell snapshots, paste cache, usage data, memories and file history. Open a document to see its linked sessions.

Markdown images do not load automatically. HTML reports are static, sandboxed previews with scripts and external resources blocked, including on direct navigation. Original report content remains available through the artifact JSON API. Interactive charts may not work in the preview.

## Search

**Cmd+K** (Ctrl+K on Windows and Linux) opens the page picker. Choose **Search history** to search the same sources as Find. The palette shows up to 30 matches. Command and file hits open the exact call in Trace. Choose **View all results** or press Cmd+Enter (Ctrl+Enter) in the search box to open Find with the same query, agent, project and category.

**Find** interleaves messages and artifacts by text relevance with literal command and path matches by recency. Each category shows its full count and up to 100 matches. The same turn can contain several matches. The preview shows nearby prompt context and recorded tool excerpts where available.

## Trace and replay

Projects and Compare place up to 20 recent calls within the recorded session span. If any timestamp is missing or outside that span, the strip shows call order instead. Open **Trace** to inspect the full sequence. Use the slider or **Play calls** to move through calls, and select the message number to open the corresponding transcript entry. The spacing represents call order, not elapsed time. The inspector shows result excerpts and durations when the archive has them.

In **Transcript**, **All** keeps the conversation visible. Expand the small lines between messages to read thinking, commands, tool calls and events. **Talk** shows only the conversation and user images. **Prompts**, **Tools** and **Events** narrow the timeline. Tool screenshots stay with the activity, not in the prompt list.

On the web, select a prompt to jump to it. On wide screens, **In this turn** links to its edits and failures. **Next failed call** opens the next recorded failure in the loaded messages. **Milestones** jumps to a recorded command or compaction. Expand a call for its archived result or diff. File reads never use the current workspace. Click outside an image or press Escape to close it.

**Replay** adds prompt and reply previews between the calls. Playback starts at one event every 1.5 seconds. On the web, use `[` and `]` to step, Space to play or pause, `+` to change speed and `0` to rewind. Links between Replay, Trace and Files keep the selected call.

Use **Next failure** to inspect a recorded error, or **Files → Change history** to step through edit and write attempts across all paths. Select a path to inspect only that file. The diff shows recorded excerpts, not a reconstruction of the file. On the web, switch between unified and split diffs. Line numbers refer to the excerpts. Nearby commands show what ran before or after a change, not whether the change fixed a problem.

## Commands and reports

**Commands** groups exact matches by frequency across the filtered history. Select a command to see its runs and open an individual call in Trace or Replay. **Show all runs** switches to chronological history. Exports always include individual runs. A recorded tool error is not necessarily a failed test.

**Insights → Errors** lets you select a class and UTC day before loading the latest 100 matching occurrences.

**Usage** groups tokens and cost by day, model, workspace or agent. Select dates on the chart to filter the totals, rows and CSV export. See [pricing](cli.md#pricing) for how estimates work.

**Secret Scan** shows potential secrets in indexed data. See [scan coverage](archive-maintenance.md#check-freshness-and-scan-coverage) for what it can miss.

## Live updates

Every write to the archive also records what it changed in a change feed: which session, and for a growing session which transcript messages. Open web pages refresh only what changed, and an open transcript shows new messages as the agent writes them. The feed lives in the archive, so a page sees changes indexed by any ccpeek process.

Only one process re-indexes an archive on file changes. `ccpeek --watch`, `ccpeek mcp` and `ccpeek tui` share a lock: the first one indexes, the others follow its changes, and one of them takes over when it exits.

## Terminal shortcuts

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
| `z`, `v`, `!`                                           | Transcript: expand or fold activity, cycle through views, jump to the next failed call              |
| `n` `N`, `i`, `esc`                                     | Transcript: select a call in the visible activity, inspect it, return to the same position          |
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

## Supported agents

| Agent       | Status            | Messages | Usage/cost | Tool calls | Notes                                                                                                                                 |
| ----------- | ----------------- | -------- | ---------- | ---------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| Claude Code | supported         | ✓        | ✓          | ✓          | Sessions, all sidecar artifacts, prompt history, incremental tail parsing                                                             |
| Pi          | supported         | ✓        | ✓          | ✓          | Documented session format; forks/branches; reported costs                                                                             |
| Codex CLI   | supported         | ✓        | ✓          | ✓          | Rollout JSONL; cumulative token counts; current `exec_command`/`shell_command` and older command arrays                               |
| OpenCode    | supported formats | ✓        | ✓          | ✓          | Native SQLite with WAL, and legacy JSON with separate part directories; tested with generated format fixtures                         |
| Antigravity | supported         | ✓        | ✓          | ✓          | Token counts when recorded, tool calls and results                                                                                    |
| Cursor      | **experimental**  | ✓        | ✓          | —          | Schema derived from fixtures, not yet validated against a real `store.db`; no tool extraction. Expect gaps until real-data validation |
