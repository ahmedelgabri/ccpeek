import { useEffect, useMemo, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import {
  api,
  fmtCount,
  type WorkflowDetail,
  type WorkflowRecord,
  type WorkflowRun,
} from "../../api";
import { fmtDuration, fullWhen, localClock } from "../../time";
import {
  CopyButton,
  EmptyNote,
  LoadError,
  Panel,
  SkeletonRows,
  useToggleSet,
} from "../../ui";

// The Workflows tab renders INDEXED native evidence — the archive's
// observation of a Claude dynamic workflow, not its execution state.
// Every status word on this page is either a literal field the source
// recorded or an evidence fact ("result recorded"); nothing claims a run
// or attempt is live. indexedAt is shown as indexing freshness, and
// journal order stands in for time — the events carry no timestamps.

// useSessionWorkflows is shared by the tab and SessionDetail's badge
// count; React Query dedupes the key, so both read one fetch.
export function useSessionWorkflows(agent: string, sessionId: string) {
  return useQuery({
    queryKey: ["workflows", agent, sessionId],
    queryFn: () => api.sessionWorkflows(agent, sessionId),
  });
}

// An attempt groups one agent id's retained occurrences: its metadata,
// snapshot progress, and every journal event in record order.
interface AttemptView {
  id: string;
  phaseTitle?: string;
  label?: string;
  model?: string;
  transcriptId?: string;
  events: WorkflowRecord[];
  progress?: WorkflowRecord;
  firstOrdinal: number;
  hasResult: boolean;
}

function collectAttempts(detail: WorkflowDetail): AttemptView[] {
  const byId = new Map<string, AttemptView>();
  const at = (id: string) => {
    let a = byId.get(id);
    if (!a) {
      a = { id, events: [], firstOrdinal: Infinity, hasResult: false };
      byId.set(id, a);
    }
    return a;
  };
  for (const src of detail.sources) {
    for (const rec of src.records) {
      const id = rec.attemptId || src.attemptId;
      if (!id) continue;
      const a = at(id);
      a.firstOrdinal = Math.min(a.firstOrdinal, rec.ordinal);
      a.phaseTitle ||= rec.phaseTitle;
      a.label ||= rec.label;
      a.model ||= rec.model;
      a.transcriptId ||= rec.transcriptId;
      switch (src.kind) {
        case "snapshot":
          a.progress = rec;
          break;
        case "metadata":
          break;
        default:
          a.events.push(rec);
          if (rec.kind === "result") a.hasResult = true;
      }
    }
  }
  return [...byId.values()].sort((a, b) => a.firstOrdinal - b.firstOrdinal);
}

// Evidence-safe status wording (feature doc §7): a result event means a
// result was recorded; a start without one is only ever "started".
function attemptStatus(a: AttemptView): string {
  if (a.hasResult) return "result recorded";
  if (a.events.length > 0) return "started, no result recorded";
  return a.progress?.status || "observed";
}

export function WorkflowsTab({
  agent,
  sessionId,
}: {
  agent: string;
  sessionId: string;
}) {
  const search = useSearch({ from: "/sessions/$agent/$sessionId" }) as {
    run?: string;
    attempt?: string;
  };
  const navigate = useNavigate({ from: "/sessions/$agent/$sessionId" });
  const runs = useSessionWorkflows(agent, sessionId);

  if (runs.isLoading) return <SkeletonRows rows={4} />;
  if (runs.error) return <LoadError error={runs.error} />;
  const list = runs.data ?? [];
  if (list.length === 0)
    return <EmptyNote>No workflow runs indexed for this session.</EmptyNote>;

  const current = list.find((r) => r.runId === search.run) ?? list[0];
  const select = (patch: { run?: string; attempt?: string }) =>
    // resetScroll: picking an attempt must not yank the reader to the
    // top; the attempt panel scrolls itself into view instead.
    void navigate({
      search: (prev: Record<string, unknown>) => ({ ...prev, ...patch }),
      replace: true,
      resetScroll: false,
    });
  return (
    <div className="space-y-4">
      {list.length > 1 && (
        <div className="overflow-hidden rounded-md border border-edge">
          {list.map((r) => (
            <button
              key={r.runId}
              type="button"
              onClick={() => select({ run: r.runId, attempt: undefined })}
              aria-current={r.runId === current.runId}
              className={`flex w-full items-baseline gap-3 border-b border-edge px-3 py-2 text-left last:border-b-0 ${
                r.runId === current.runId
                  ? "bg-surface-2/60"
                  : "bg-surface-1 hover:bg-surface-2/40"
              }`}
            >
              <span
                className="min-w-0 flex-1 truncate font-mono text-xs"
                title={r.summary || r.name || r.runId}
              >
                {r.summary || r.name || r.runId}
                {r.name && (
                  <span className="ml-2 text-ink-faint">{r.name}</span>
                )}
              </span>
              {r.status && (
                <span className="shrink-0 rounded bg-surface-2 px-1.5 py-0.5 font-mono text-micro text-ink-dim">
                  {r.status}
                </span>
              )}
              {r.partial && (
                <span
                  className="shrink-0 rounded bg-warn/15 px-1.5 py-0.5 font-mono text-micro text-warn"
                  title="At least one source's last observation was incomplete; evidence may grow."
                >
                  partial
                </span>
              )}
              <span className="shrink-0 font-mono text-micro text-ink-faint tabular-nums">
                {fmtCount(r.attempts?.length ?? 0)} attempts
              </span>
            </button>
          ))}
        </div>
      )}
      <RunView
        key={current.runId}
        agent={agent}
        sessionId={sessionId}
        run={current}
        attemptId={search.attempt}
        onSelectAttempt={(id) => select({ attempt: id })}
      />
    </div>
  );
}

function RunView({
  agent,
  sessionId,
  run,
  attemptId,
  onSelectAttempt,
}: {
  agent: string;
  sessionId: string;
  run: WorkflowRun;
  attemptId?: string;
  onSelectAttempt: (id: string) => void;
}) {
  const q = useQuery({
    queryKey: ["workflow", agent, sessionId, run.runId],
    queryFn: () => api.sessionWorkflow(agent, sessionId, run.runId),
  });
  const attempts = useMemo(
    () => (q.data ? collectAttempts(q.data) : []),
    [q.data],
  );
  const [collapsedPhases, togglePhase] = useToggleSet<string>();
  if (q.isLoading) return <SkeletonRows rows={4} />;
  if (q.error) return <LoadError error={q.error} />;
  const detail = q.data!;

  // Declared phases order the groups; observed phase titles that no
  // declared phase covers get their own trailing group — an undeclared
  // phase is recorded observation, not a rendering error.
  const byPhase = new Map<string, AttemptView[]>();
  for (const a of attempts) {
    const key = a.phaseTitle ?? "";
    const list = byPhase.get(key) ?? [];
    list.push(a);
    byPhase.set(key, list);
  }
  const groups: {
    title: string;
    declared: boolean;
    detail?: string;
    attempts: AttemptView[];
  }[] = [];
  for (const p of detail.phases ?? []) {
    groups.push({
      title: p.title,
      declared: true,
      detail: p.detail,
      attempts: byPhase.get(p.title) ?? [],
    });
    byPhase.delete(p.title);
  }
  for (const [title, list] of byPhase) {
    groups.push({
      title: title || "(unphased)",
      declared: false,
      attempts: list,
    });
  }
  const truncated = detail.sources.filter((s) => s.truncated);
  const selected = attempts.find((a) => a.id === attemptId);

  return (
    <div className="space-y-4">
      <Panel label="run">
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 px-3 py-2.5">
          <span className="font-mono text-sm">
            {detail.name || detail.runId}
          </span>
          {detail.status && (
            <span className="rounded bg-surface-2 px-1.5 py-0.5 font-mono text-micro text-ink-dim">
              {detail.status}
            </span>
          )}
          {run.partial && (
            <span className="rounded bg-warn/15 px-1.5 py-0.5 font-mono text-micro text-warn">
              partial observation
            </span>
          )}
          {detail.model && (
            <span className="font-mono text-micro text-ink-dim">
              {detail.model}
            </span>
          )}
          <span
            className="ml-auto font-mono text-micro text-ink-faint"
            title={fullWhen(run.indexedAt)}
          >
            indexed {localClock(run.indexedAt)}
          </span>
          <CopyButton text={detail.runId} />
        </div>
        <p className="border-t border-edge px-3 py-1.5 font-mono text-micro text-ink-faint">
          {detail.runId} · {detail.sources.map((s) => s.kind).join(" + ") ||
            "no sources"}
        </p>
        {detail.summary && (
          <p className="border-t border-edge px-3 py-1.5 text-xs text-ink-dim">
            {detail.summary}
          </p>
        )}
      </Panel>
      {truncated.length > 0 && (
        <p className="rounded-md border border-warn/40 bg-warn/10 px-3 py-2 text-sm text-warn">
          {truncated.map((s) => s.kind).join(" and ")} evidence truncated at
          the read limit — {truncated
            .map((s) => `${s.total} records`)
            .join(", ")}{" "}
          stored.
        </p>
      )}
      {groups.map((g) => (
        <Panel key={g.title}>
          <button
            type="button"
            onClick={() => togglePhase(g.title)}
            aria-expanded={!collapsedPhases.has(g.title)}
            className="flex w-full items-baseline gap-2 border-b border-edge px-3 py-2 text-left hover:bg-surface-2/40"
          >
            <span className="shrink-0 font-mono text-micro text-accent">
              {collapsedPhases.has(g.title) ? "▸" : "▾"}
            </span>
            <h2 className="microlabel shrink-0">
              {g.title}
              {g.declared ? "" : " (observed)"}
            </h2>
            {g.detail && (
              <span
                className="min-w-0 flex-1 truncate font-mono text-micro text-ink-faint normal-case"
                title={g.detail}
              >
                {g.detail}
              </span>
            )}
            <span className="ml-auto shrink-0 font-mono text-micro text-ink-faint">
              {g.attempts.length}{" "}
              {g.attempts.length === 1 ? "attempt" : "attempts"}
            </span>
          </button>
          {!collapsedPhases.has(g.title) &&
            (g.attempts.length === 0 ? (
              <EmptyNote>Declared phase; no attempts recorded.</EmptyNote>
            ) : (
              <ul className="divide-y divide-edge">
                {g.attempts.map((a) => (
                  <AttemptRow
                    key={a.id}
                    agent={agent}
                    a={a}
                    selected={a.id === attemptId}
                    onSelect={() => onSelectAttempt(a.id)}
                  />
                ))}
              </ul>
            ))}
        </Panel>
      ))}
      {selected && (
        <AttemptPanel
          agent={agent}
          sessionId={sessionId}
          run={run}
          attempt={selected}
        />
      )}
    </div>
  );
}

function AttemptRow({
  agent,
  a,
  selected,
  onSelect,
}: {
  agent: string;
  a: AttemptView;
  selected: boolean;
  onSelect: () => void;
}) {
  // The row toggles evidence; the inline link jumps straight to the
  // attempt's transcript session (the actual prompt and result). They
  // are siblings — a link cannot live inside a button.
  return (
    <li className="flex items-stretch">
      <button
        type="button"
        onClick={onSelect}
        aria-expanded={selected}
        className={`flex min-w-0 flex-1 items-baseline gap-3 px-3 py-2 text-left ${
          selected ? "bg-surface-2/60" : "bg-surface-1 hover:bg-surface-2/40"
        }`}
      >
        <span className="shrink-0 font-mono text-micro text-accent">
          {selected ? "▾" : "▸"}
        </span>
        <span className="min-w-0 flex-1 truncate font-mono text-xs">
          {a.label || a.id}
          {a.label && <span className="ml-2 text-ink-faint">{a.id}</span>}
        </span>
        {a.model && (
          <span className="shrink-0 font-mono text-micro text-ink-dim">
            {a.model}
          </span>
        )}
        <span className="shrink-0 font-mono text-micro text-ink-faint">
          {attemptStatus(a)}
        </span>
      </button>
      {a.transcriptId && (
        <Link
          to="/sessions/$agent/$sessionId"
          params={{ agent, sessionId: a.transcriptId }}
          title={`Open transcript session ${a.transcriptId}`}
          className="flex shrink-0 items-center border-l border-edge px-2 font-mono text-micro text-accent hover:bg-surface-2"
        >
          transcript →
        </Link>
      )}
    </li>
  );
}

// The attempt panel shows the recorded metadata and journal sequence, and
// links to the attempt's transcript session for the actual prompt and
// activity. Raw native JSON stays behind a lazy full=true fetch — it is
// verbatim evidence, not secret-scanned content.
function AttemptPanel({
  agent,
  sessionId,
  run,
  attempt,
}: {
  agent: string;
  sessionId: string;
  run: WorkflowRun;
  attempt: AttemptView;
}) {
  const [open, toggle] = useToggleSet<string>();
  // The panel renders at the bottom of the run view; bring it into view
  // when an attempt is selected so selection never looks like a no-op.
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    ref.current?.scrollIntoView({ block: "nearest" });
  }, [attempt.id]);
  const full = useQuery({
    queryKey: ["workflow", agent, sessionId, run.runId, "full"],
    queryFn: () => api.sessionWorkflow(agent, sessionId, run.runId, true),
    enabled: open.size > 0,
  });
  const rawEvents = useMemo(() => {
    if (!full.data) return [];
    const out: WorkflowRecord[] = [];
    for (const s of full.data.sources) {
      for (const rec of s.records) {
        if ((rec.attemptId || s.attemptId) === attempt.id) out.push(rec);
      }
    }
    return out;
  }, [full.data, attempt.id]);

  return (
    <div ref={ref}>
      <Panel label={`attempt ${attempt.id}`}>
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 px-3 py-2.5">
        {attempt.label && (
          <span className="font-mono text-sm">{attempt.label}</span>
        )}
        {attempt.model && (
          <span className="font-mono text-micro text-ink-dim">
            {attempt.model}
          </span>
        )}
        {attempt.phaseTitle && (
          <span className="rounded bg-surface-2 px-1.5 py-0.5 font-mono text-micro text-ink-dim">
            {attempt.phaseTitle}
          </span>
        )}
        <span className="font-mono text-micro text-ink-faint">
          {attemptStatus(attempt)}
        </span>
        {attempt.progress?.startedAt !== undefined && (
          <span
            className="font-mono text-micro text-ink-faint"
            title={fullWhen(new Date(attempt.progress.startedAt).toISOString())}
          >
            started{" "}
            {localClock(new Date(attempt.progress.startedAt).toISOString())}
            {attempt.progress.lastProgressAt !== undefined &&
              ` → last progress ${localClock(new Date(attempt.progress.lastProgressAt).toISOString())}`}
            {attempt.progress.durationMs !== undefined &&
              ` · ${fmtDuration(attempt.progress.durationMs)} recorded`}
          </span>
        )}
        <span className="ml-auto flex gap-2">
          {attempt.transcriptId && (
            <Link
              to="/sessions/$agent/$sessionId"
              params={{ agent, sessionId: attempt.transcriptId }}
              className="shrink-0 rounded border border-accent/40 px-2 py-0.5 font-mono text-meta text-accent hover:bg-surface-2"
            >
              open transcript →
            </Link>
          )}
          <CopyButton text={attempt.id} />
        </span>
      </div>
      {attempt.events.length > 0 && (
        <ul className="divide-y divide-edge border-t border-edge">
          {attempt.events.map((e) => (
            <li
              key={e.ordinal}
              className="flex items-baseline gap-3 px-3 py-1.5"
            >
              <span className="shrink-0 rounded bg-surface-2 px-1.5 py-0.5 font-mono text-micro text-accent">
                {e.kind}
              </span>
              <span className="min-w-0 flex-1 truncate font-mono text-xs text-ink-dim">
                {e.label || e.callKey || ""}
              </span>
              {e.callKey && e.label && (
                <span className="shrink-0 font-mono text-micro text-ink-faint">
                  {e.callKey}
                </span>
              )}
              {e.line !== undefined && e.line > 0 && (
                <span className="shrink-0 font-mono text-micro text-ink-faint tabular-nums">
                  line {e.line}
                </span>
              )}
              <button
                type="button"
                onClick={() => toggle(String(e.ordinal))}
                aria-expanded={open.has(String(e.ordinal))}
                className="shrink-0 rounded border border-edge px-1.5 py-0.5 font-mono text-micro text-ink-faint hover:border-edge-strong hover:text-ink"
              >
                {open.has(String(e.ordinal)) ? "hide raw" : "raw"}
              </button>
            </li>
          ))}
        </ul>
      )}
      {[...open].map((ordinal) => {
        const rec = rawEvents.find((r) => String(r.ordinal) === ordinal);
        return (
          <div key={ordinal} className="border-t border-edge px-3 py-2">
            <p className="mb-1 font-mono text-micro text-ink-faint">
              record {ordinal}
              {rec?.callKey ? ` · ${rec.callKey}` : ""} · native JSON, not
              secret-scanned
            </p>
            {full.isLoading && (
              <p className="font-mono text-meta text-ink-faint">
                Loading native evidence…
              </p>
            )}
            {full.error && <LoadError error={full.error} compact />}
            {rec?.raw !== undefined && (
              <pre className="max-h-96 overflow-auto rounded bg-surface-2/60 p-2 font-mono text-xs leading-relaxed whitespace-pre-wrap break-words">
                {JSON.stringify(rec.raw, null, 2)}
              </pre>
            )}
            {full.data && rec === undefined && (
              <p className="font-mono text-meta text-ink-faint">
                Record not in the retained page of this source.
              </p>
            )}
          </div>
        );
      })}
      </Panel>
    </div>
  );
}
