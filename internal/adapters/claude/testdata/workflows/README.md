# Overview

These fixtures capture native file shapes inspected structurally on 2026-12-02.
The associated transcript reports Claude Code `2.1.330`. Private research notes live
outside the commit candidate set in `.dev-notes/workflow-inspector/`; this contract
and its synthetic fixtures are self-contained.

All fixture values and script bodies are synthetic. No private prompts, reports, paths,
or script text were copied. Scripts are inert input; never execute them in a test.
The fixture script demonstrates metadata shape only, it does not reproduce execution.

## Evidence & limits

The source has progressed since the original research. Its run record now says
`status: completed`; it contains a `result`, seven agent progress entries with `state: done`,
and four phase entries. This supports displaying **recorded completed status** for this
snapshot. It does not establish live process state or every possible native status.

| Fixture | Verified shape |
| --- | --- |
| `run-completed.json` | All observed top-level run fields; structured phases; both observed agent progress field variants |
| `journal-replacement.jsonl` | Same 17-event topology: one `launched`, nine `started`, seven `result`; two earlier reviewer attempts have no result |
| `agent-a0000000000000008.meta.json` | All observed metadata fields, with synthetic values |

`result` is application-defined JSON. Fixture result bodies deliberately use a small
synthetic object rather than preserve the private application's report schema.
The observed result bodies were objects, but that alone does not prove objects are the
only legal native return value.

The snapshot provides `workflowName`, `phases` (`title`, `detail`), and `defaultModel`
directly. Prefer those fields. No JavaScript metadata extractor is required for this
observed variant. Missing structured metadata should yield a partial view first.

## Checkpoint 2 parser contract

The package-private parsers in `../../workflow.go` implement this narrow contract.
`../../workflow_ingest.go` connects them to independent source discovery and the
archive's source-owned workflow records. No scripts execute.

| Input | Retain & interpret |
| --- | --- |
| Run snapshot | Native run ID, structured metadata, raw status, recorded result, source provenance |
| `workflow_phase` | `index`, `title`; preserve declared ordering separately from event order |
| `workflow_agent` | Native agent ID, label, phase coordinates, raw state; previews are not full prompts/results |
| `launched` | Ordered event only; this sample contains no other fields |
| `started` | Opaque `key`, `agentId`, `label`, `phase`, source line/order |
| `result` | Opaque `key`, `agentId`, arbitrary retained result JSON, `sessionId`, `toolsUsed`, `remoteControlDeviceReport` |
| Agent metadata | Description, model, phase and workflow association; optional fields must remain optional |

The first four progress agents have `cached: true`. They omit `attempt`, usage and tool
detail fields. The remaining three omit `cached`, and include `attempt`, `queuedAt`,
`lastToolName`, `lastToolSummary`, `promptFramed`, `tokens`, `toolCalls`, and `durationMs`.
Absence of `cached` must not be interpreted as an explicitly recorded false value.
Keep native usage separate until accounting across replay is verified.

`timestamp` is an ISO timestamp; `startTime` and progress timestamps are 13-digit integers
consistent with epoch milliseconds. Their precise lifecycle meanings remain unverified.
Journal events have no timestamp. Never assign a snapshot timestamp to each event.

## Identity gate

Native keys have the observed form `v2:<64 hex characters>`. Treat the entire string as
opaque. Two review keys each recur with another agent ID; results reference the newer
IDs. Result `sessionId` values match the parent session, not the agent ID.

Persist attempts by evidenced run/agent coordinates and retain every start's source order.
Matching keys support a candidate relationship between attempts. They do not prove that
all equal keys globally represent one logical invocation. Keep earlier attempts visible,
without inventing why they stopped.

**Still unresolved:** repeated identical calls in a loop, key generation, cached replay
event behavior, automatic retry versus manual resume, and whether `attempt` in progress
corresponds to the journal's replacement history. No controlled execution was performed.
Do not finalize a unique logical-call constraint on `(run, key)` yet.

## Next steps

Checkpoint 2 tests cover these fixtures plus in-memory adversarial cases for unknown
events, malformed complete lines and incomplete trailing writes. Those are test inputs,
not claims about observed native events. Run them with:

```sh
go test ./internal/adapters/claude -run Workflow -count=1 -v
```

Snapshots and journals have a 32 MiB source limit. Metadata and individual journal
records have a 1 MiB limit. Journal physical lines and each snapshot phase/progress
array are capped at 100,000 entries. These are implementation limits, not native format
guarantees; larger histories need a deliberate streaming/batching design before integration.

Source read errors and source/count limit errors return no accepted batch. Future
ingestion must preserve prior indexed state on those errors. Malformed or oversized
complete journal records produce diagnostics and advance the consumed byte boundary.
Every unterminated final record is deferred, even if it contains valid JSON. Locations
are relative to the reader input: one-based lines, zero-based byte offsets.

Discovery and archive tests now cover historical backfill, independent metadata
updates and retained evidence after restart. Adapter integration rejects empty or
unfinished journals so an in-progress rewrite cannot clear existing records.
Malformed complete records preserve prior evidence at existing ordinals; valid
unknown variants retain diagnostics without blocking source reconciliation.

Snapshot and metadata parsing require a complete JSON object; a snapshot also requires `runId`.
An empty metadata object remains valid because metadata fields are optional.

Failure, cancellation, pause and permission-blocked records were not observed. Snapshot
rewrites during execution and resume were not observed directly either. A single completed
snapshot cannot settle those behaviors; the UI must retain uncertainty where evidence ends.
