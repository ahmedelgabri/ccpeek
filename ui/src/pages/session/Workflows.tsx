import { useEffect, useMemo, useRef, type ReactNode } from "react";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import {
  api,
  fmtCount,
  type WorkflowAttempt,
  type WorkflowSourceView,
} from "../../api";
import { LoadMore, usePagedList } from "../../paged";
import { sessionKey } from "../../live";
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

const RUN_PAGE = 50;
const EVENT_PAGE = 200;

// useSessionWorkflows is SessionDetail's badge count and tab gate: the
// first page of runs is enough to know the tab has content.
export function useSessionWorkflows(agent: string, sessionId: string) {
  return useQuery({
    queryKey: [...sessionKey(agent, sessionId), "workflows"],
    queryFn: () => api.sessionWorkflows(agent, sessionId),
  });
}

// A selection that no longer resolves gets an explicit state rather than
// silently showing something else under the old URL.
const isNotFound = (err: unknown) =>
  err instanceof Error && err.message.startsWith("404");

function Unavailable({
  children,
  action,
}: {
  children: ReactNode;
  action?: ReactNode;
}) {
  return (
    <div
      role="status"
      className="flex flex-wrap items-baseline gap-3 rounded-md border border-warn/40 bg-surface-1 px-3 py-2.5 text-sm text-ink-dim"
    >
      <span className="min-w-0 flex-1">{children}</span>
      {action}
    </div>
  );
}

function ActionButton({
  onClick,
  children,
}: {
  onClick: () => void;
  children: ReactNode;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="shrink-0 rounded border border-edge px-2 py-0.5 font-mono text-micro text-accent hover:bg-surface-2"
    >
      {children}
    </button>
  );
}

// Evidence-safe status wording (feature doc §7), from the server's
// uncapped per-attempt counts: a result event means a result was
// recorded; a start without one is only ever "started".
function attemptStatus(a: WorkflowAttempt): string {
  if (a.results > 0) return "result recorded";
  if (a.events > 0) return "started, no result recorded";
  return a.status || "observed";
}

function isoOf(ms: number): string {
  const date = new Date(ms);
  // Native int64 timestamps can exceed the browser's supported date range.
  return Number.isNaN(date.getTime()) ? "" : date.toISOString();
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
  const runs = usePagedList(
    [...sessionKey(agent, sessionId), "workflows", "paged"],
    (offset) => api.sessionWorkflows(agent, sessionId, offset, RUN_PAGE),
    RUN_PAGE,
  );
  const select = (patch: { run?: string; attempt?: string }) =>
    // resetScroll: picking an attempt must not yank the reader to the
    // top; the attempt panel scrolls itself into view instead.
    void navigate({
      search: (prev: Record<string, unknown>) => ({ ...prev, ...patch }),
      replace: true,
      resetScroll: false,
    });
  // Pin the resolved run into the URL. The list is ordered by freshest
  // observation, so without this a live update to another run would move
  // it to the top and switch the inspector out from under the reader.
  const latest = runs.rows[0]?.runId;
  useEffect(() => {
    if (!search.run && latest) select({ run: latest });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [search.run, latest]);

  if (runs.isLoading) return <SkeletonRows rows={4} />;
  if (runs.error) return <LoadError error={runs.error} />;
  const runId = search.run ?? latest;
  if (!runId)
    return <EmptyNote>No workflow runs indexed for this session.</EmptyNote>;

  return (
    <div className="space-y-4">
      {(runs.rows.length > 1 || runs.hasNextPage) && (
        <div>
          <div className="overflow-hidden rounded-md border border-edge">
            {runs.rows.map((r) => (
              <button
                key={r.runId}
                type="button"
                onClick={() => select({ run: r.runId, attempt: undefined })}
                aria-current={r.runId === runId}
                className={`flex w-full items-baseline gap-3 border-b border-edge px-3 py-2 text-left last:border-b-0 ${
                  r.runId === runId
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
          <LoadMore
            hasNextPage={runs.hasNextPage}
            isFetchingNextPage={runs.isFetchingNextPage}
            onLoadMore={runs.fetchNextPage}
          />
        </div>
      )}
      <RunView
        key={runId}
        agent={agent}
        sessionId={sessionId}
        runId={runId}
        attemptId={search.attempt}
        onSelectAttempt={(id) => select({ run: runId, attempt: id })}
        onShowLatest={
          latest && latest !== runId
            ? () => select({ run: latest, attempt: undefined })
            : undefined
        }
      />
    </div>
  );
}

function RunView({
  agent,
  sessionId,
  runId,
  attemptId,
  onSelectAttempt,
  onShowLatest,
}: {
  agent: string;
  sessionId: string;
  runId: string;
  attemptId?: string;
  onSelectAttempt: (id: string | undefined) => void;
  onShowLatest?: () => void;
}) {
  // The run is fetched by its own id — never resolved through the loaded
  // list page, so a run on a later page (or a stale link) behaves the same.
  const q = useQuery({
    queryKey: [...sessionKey(agent, sessionId), "workflow", runId],
    queryFn: () => api.sessionWorkflow(agent, sessionId, runId),
  });
  const [collapsedPhases, togglePhase] = useToggleSet<string>();
  const journals = useMemo(
    () => q.data?.sources.filter((s) => s.kind === "journal") ?? [],
    [q.data],
  );
  if (q.isLoading) return <SkeletonRows rows={4} />;
  if (q.error && isNotFound(q.error))
    return (
      <Unavailable
        action={
          onShowLatest && (
            <ActionButton onClick={onShowLatest}>show latest run</ActionButton>
          )
        }
      >
        Run <span className="font-mono">{runId}</span> is not in this
        session's archive.
      </Unavailable>
    );
  if (q.error) return <LoadError error={q.error} />;
  const detail = q.data!;
  const attempts = detail.attempts ?? [];
  const partial = detail.sources.some((s) => s.partial);
  const indexedAt = detail.sources.reduce(
    (m, s) => (s.indexedAt > m ? s.indexedAt : m),
    "",
  );

  // Declared phases order the groups; observed phase titles that no
  // declared phase covers get their own trailing group — an undeclared
  // phase is recorded observation, not a rendering error.
  const byPhase = new Map<string, WorkflowAttempt[]>();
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
    attempts: WorkflowAttempt[];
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
          {partial && (
            <span
              className="rounded bg-warn/15 px-1.5 py-0.5 font-mono text-micro text-warn"
              title="A source's last observation was incomplete or shorter than its stored history; archived evidence is kept."
            >
              partial observation
            </span>
          )}
          {detail.model && (
            <span className="font-mono text-micro text-ink-dim">
              {detail.model}
            </span>
          )}
          {indexedAt && (
            <span
              className="ml-auto font-mono text-micro text-ink-faint"
              title={fullWhen(indexedAt)}
            >
              indexed {localClock(indexedAt)}
            </span>
          )}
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
      {attemptId && !selected && (
        <Unavailable
          action={
            <ActionButton onClick={() => onSelectAttempt(undefined)}>
              clear selection
            </ActionButton>
          }
        >
          Attempt <span className="font-mono">{attemptId}</span> is not
          recorded in this run.
        </Unavailable>
      )}
      {selected && (
        <AttemptPanel
          agent={agent}
          sessionId={sessionId}
          runId={runId}
          attempt={selected}
          journals={journals}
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
  a: WorkflowAttempt;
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

// The attempt panel shows the recorded metadata and timing, then each
// journal source's events for this attempt, paged by cursor so every
// stored record stays reachable. Prompt and result text live in the
// linked transcript session.
function AttemptPanel({
  agent,
  sessionId,
  runId,
  attempt,
  journals,
}: {
  agent: string;
  sessionId: string;
  runId: string;
  attempt: WorkflowAttempt;
  journals: WorkflowSourceView[];
}) {
  // The panel renders at the bottom of the run view; bring it into view
  // when an attempt is selected so selection never looks like a no-op.
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    ref.current?.scrollIntoView({ block: "nearest" });
  }, [attempt.id]);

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
          {attempt.startedAt !== undefined && (
            <span
              className="font-mono text-micro text-ink-faint"
              title={fullWhen(isoOf(attempt.startedAt))}
            >
              started {localClock(isoOf(attempt.startedAt)) || "unknown"}
              {attempt.lastProgressAt !== undefined &&
                ` → last progress ${localClock(isoOf(attempt.lastProgressAt)) || "unknown"}`}
              {attempt.durationMs !== undefined &&
                ` · ${fmtDuration(attempt.durationMs)} recorded`}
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
        {journals.map((src) => (
          <SourceEvents
            key={src.sourceId}
            agent={agent}
            sessionId={sessionId}
            runId={runId}
            sourceId={src.sourceId}
            attemptId={attempt.id}
          />
        ))}
      </Panel>
    </div>
  );
}

// SourceEvents pages one journal source's records for one attempt. Raw
// disclosure is keyed on (source, ordinal) — ordinals repeat across
// sources, so ordinal alone can name another source's record.
function SourceEvents({
  agent,
  sessionId,
  runId,
  sourceId,
  attemptId,
}: {
  agent: string;
  sessionId: string;
  runId: string;
  sourceId: number;
  attemptId: string;
}) {
  const q = useInfiniteQuery({
    queryKey: [...sessionKey(agent, sessionId), "workflow", runId, "events", sourceId, attemptId],
    queryFn: ({ pageParam }) =>
      api.sessionWorkflow(agent, sessionId, runId, {
        source: sourceId,
        attempt: attemptId,
        from: pageParam,
        limit: EVENT_PAGE,
      }),
    initialPageParam: 0,
    getNextPageParam: (last) => last.sources[0]?.nextFrom,
  });
  const [open, toggle] = useToggleSet<string>();
  if (q.isLoading) return <SkeletonRows rows={2} />;
  if (q.error) return <LoadError error={q.error} compact />;
  const pages = q.data?.pages ?? [];
  const events = pages.flatMap((p) => p.sources[0]?.records ?? []);
  if (events.length === 0) return null;
  const total = pages[0]?.sources[0]?.total ?? events.length;
  return (
    <div className="border-t border-edge">
      <ul className="divide-y divide-edge">
        {events.map((e) => {
          const key = `${sourceId}:${e.ordinal}`;
          return (
            <li key={key}>
              <div className="flex items-baseline gap-3 px-3 py-1.5">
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
                  onClick={() => toggle(key)}
                  aria-expanded={open.has(key)}
                  className="shrink-0 rounded border border-edge px-1.5 py-0.5 font-mono text-micro text-ink-faint hover:border-edge-strong hover:text-ink"
                >
                  {open.has(key) ? "hide raw" : "raw"}
                </button>
              </div>
              {open.has(key) && (
                <RawRecord
                  agent={agent}
                  sessionId={sessionId}
                  runId={runId}
                  sourceId={sourceId}
                  ordinal={e.ordinal}
                />
              )}
            </li>
          );
        })}
      </ul>
      {(q.hasNextPage || events.length < total) && (
        <div className="px-3 pb-3">
          <p className="mt-2 font-mono text-micro text-ink-faint">
            showing {fmtCount(events.length)} of {fmtCount(total)} events
          </p>
          <LoadMore
            hasNextPage={q.hasNextPage}
            isFetchingNextPage={q.isFetchingNextPage}
            onLoadMore={() => void q.fetchNextPage()}
          />
        </div>
      )}
    </div>
  );
}

// RawRecord fetches exactly one record by (source, ordinal) with
// full=true, so the payload shown is always the row it sits under.
function RawRecord({
  agent,
  sessionId,
  runId,
  sourceId,
  ordinal,
}: {
  agent: string;
  sessionId: string;
  runId: string;
  sourceId: number;
  ordinal: number;
}) {
  const q = useQuery({
    queryKey: [...sessionKey(agent, sessionId), "workflow", runId, "raw", sourceId, ordinal],
    queryFn: () =>
      api.sessionWorkflow(agent, sessionId, runId, {
        source: sourceId,
        from: ordinal,
        limit: 1,
        full: true,
      }),
  });
  const rec = q.data?.sources[0]?.records[0];
  return (
    <div className="px-3 pb-2">
      <p className="mb-1 font-mono text-micro text-ink-faint">
        source {sourceId} · record {ordinal} · native JSON, not secret-scanned
      </p>
      {q.isLoading && (
        <p className="font-mono text-meta text-ink-faint">
          Loading native evidence…
        </p>
      )}
      {q.error && <LoadError error={q.error} compact />}
      {rec && rec.ordinal === ordinal ? (
        <pre className="max-h-96 overflow-auto rounded bg-surface-2/60 p-2 font-mono text-xs leading-relaxed whitespace-pre-wrap break-words">
          {JSON.stringify(rec.raw, null, 2)}
        </pre>
      ) : (
        q.data && (
          <p className="font-mono text-meta text-ink-faint">
            Record is no longer stored for this source.
          </p>
        )
      )}
    </div>
  );
}
