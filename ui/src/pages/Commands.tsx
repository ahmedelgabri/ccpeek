import { useRef, useState } from "react";
import { InspectorPages, LoadMore, usePagedList } from "../paged";
import { Link, useSearch } from "@tanstack/react-router";
import { api, plural, shortPath, type CommandRow } from "../api";
import { fmtWhen, fullWhen } from "../time";
import { useHighlight } from "../highlight";
import { useRowWindow } from "../windowed";
import {
  AgentDot,
  CopyButton,
  EmptyNote,
  FilterBar,
  inputCls,
  LoadError,
  Loading,
  PageHeader,
  PageSplit,
  SkeletonRows,
  useSetFilter,
  useSlashFocus,
  useUrlText,
} from "../ui";

const FORMATS = ["zsh", "bash", "fish", "plain"] as const;
const PAGE = 100;

// Global command browser: every shell command any agent ran, newest
// first, each row linking back to its session — plus one-click export
// into real shell history files (same formats as `ccpeek export`).
export function CommandsPage() {
  // Filters live in the URL, like every other data view: a narrowed
  // command list is a link you can send or bookmark, and the back button
  // walks back through the narrowing. They used to be component state, so
  // the one thing you could not do with a filtered view was keep it.
  const [grouped, setGrouped] = useState(true);
  const search = useSearch({ from: "/commands" });
  const setFilter = useSetFilter("/commands");
  const q = search.q ?? "";
  const agent = search.agent ?? "";
  const since = search.since ?? "";
  const until = search.until ?? "";

  // Settled before it reaches the URL and the query: the filter used to
  // fire one full-text request per keystroke.
  const [qInput, setQInput] = useUrlText(q, (v) => setFilter({ q: v }));
  const filterBox = useRef<HTMLInputElement>(null);
  useSlashFocus(filterBox);

  // Offset pages of a fixed size: a growing single limit would silently
  // stop at the server's cap and hide everything past it.
  const {
    rows,
    isLoading,
    error,
    hasNextPage,
    isFetchingNextPage,
    fetchNextPage,
  } = usePagedList(
    ["commands", q, agent, since, until, grouped],
    (offset) =>
      api.commands({
        grouped: grouped ? "true" : undefined,
        query: q,
        agent,
        since,
        until,
        limit: String(PAGE),
        offset: String(offset),
      }),
    PAGE,
  );
  // Windowed: each row carries a highlighted <pre>, so a browser scrolled
  // through five pages was 500 syntax-highlighted blocks in the DOM at
  // once. Only the on-screen slice is mounted, and highlighting re-runs
  // for each new slice rather than once over everything.
  const { listRef, virtualizer, virtualItems } = useRowWindow<
    CommandRow,
    HTMLUListElement
  >(rows, (c, i) => `${c.sessionId}-${c.at}-${i}`, 76);
  // Keyed on the window's edges: virtualItems is a new array every render,
  // so depending on its identity ran the pass on all of them.
  useHighlight(listRef, [
    rows,
    virtualItems[0]?.key,
    virtualItems[virtualItems.length - 1]?.key,
  ]);

  // No limit: the export endpoint pages to completion server-side, and a
  // shell history file that stops at a thousand commands is not the user's
  // history — it is the first page of it, silently.
  const exportURL = (format: string) => {
    const p = new URLSearchParams({ format });
    if (q) p.set("query", q);
    if (agent) p.set("agent", agent);
    if (since) p.set("since", since);
    if (until) p.set("until", until);
    return `/api/v1/commands?${p.toString()}`;
  };

  return (
    <div>
      <PageHeader title="Commands">
        <FilterBar
          since={since}
          until={until}
          onRange={(sv, uv) => setFilter({ since: sv, until: uv })}
          agent={agent}
          onAgent={(v) => setFilter({ agent: v })}
        >
          <input
            type="search"
            ref={filterBox}
            value={qInput}
            onChange={(e) => setQInput(e.target.value)}
            placeholder="Filter commands…"
            aria-label="Filter commands"
            title="Press / to focus"
            className={`w-64 ${inputCls}`}
          />
          <button
            type="button"
            className="trace-link"
            onClick={() => setGrouped(!grouped)}
          >
            {grouped ? "Show all runs" : "Group exact matches"}
          </button>
          <details className="relative">
            <summary className="cursor-pointer list-none rounded-md border border-edge px-3 py-1.5 font-mono text-xs text-ink-dim hover:text-ink">
              export ▾
            </summary>
            <div className="absolute right-0 z-10 mt-1 w-40 overflow-hidden rounded-md border border-edge bg-surface-1 font-mono text-xs shadow-lg">
              {FORMATS.map((f) => (
                <a
                  key={f}
                  href={exportURL(f)}
                  download
                  className="block px-3 py-1.5 text-ink-dim hover:bg-surface-2 hover:text-ink"
                >
                  {f} history
                </a>
              ))}
              <div className="border-t border-edge px-3 py-1.5 text-micro text-ink-faint">
                every command matching the current filters
              </div>
            </div>
          </details>
        </FilterBar>
      </PageHeader>

      {error && <LoadError error={error} />}
      {isLoading && (
        <Loading label="Loading commands…">
          <SkeletonRows rows={8} />
        </Loading>
      )}
      {!isLoading && !error && rows.length === 0 && (
        <EmptyNote>No commands match.</EmptyNote>
      )}

      {grouped && rows[0]?.runs && (
        <CommandGroups
          rows={rows}
          filters={{ agent, since, until, query: q }}
        />
      )}
      <ul
        hidden={grouped}
        ref={listRef}
        className="relative overflow-hidden rounded-md border border-edge"
        style={{ height: virtualizer.getTotalSize() }}
      >
        {virtualItems.map((vi) => {
          const c = rows[vi.index];
          return (
            <li
              key={vi.key}
              data-index={vi.index}
              ref={virtualizer.measureElement}
              className="group absolute top-0 left-0 w-full border-b border-edge bg-surface-1 px-3 py-2 transition-colors hover:bg-surface-2/40"
              style={{
                transform: `translateY(${vi.start - virtualizer.options.scrollMargin}px)`,
              }}
            >
              <div className="mb-1 flex min-w-0 items-center gap-2 font-mono text-meta text-ink-faint">
                <AgentDot agent={c.agent} />
                {c.cwd && (
                  <span className="min-w-0 truncate">{shortPath(c.cwd)}</span>
                )}
                <Link
                  to="/sessions/$agent/$sessionId"
                  params={{ agent: c.agent, sessionId: c.sessionId }}
                  search={{ tab: "commands" }}
                  className="shrink-0 hover:text-accent"
                >
                  session {c.sessionId.slice(0, 8)}
                </Link>
                <span
                  title={fullWhen(c.at ?? "")}
                  className="ml-auto shrink-0 tabular-nums"
                >
                  {fmtWhen(c.at ?? "")}
                </span>
                <span className={c.status === "error" ? "text-warn" : ""}>
                  {c.status || "—"}
                </span>
                <CopyButton text={c.command} />
              </div>
              <pre className="overflow-x-auto text-xs leading-relaxed">
                <code className="language-bash block break-words whitespace-pre-wrap">
                  {c.command}
                </code>
              </pre>
            </li>
          );
        })}
      </ul>

      <LoadMore
        hasNextPage={hasNextPage}
        isFetchingNextPage={isFetchingNextPage}
        onLoadMore={fetchNextPage}
      />
    </div>
  );
}

type Filters = Parameters<typeof api.commands>[0];
function CommandGroups({
  rows,
  filters,
}: {
  rows: CommandRow[];
  filters: Filters;
}) {
  const [selected, select] = useState("");
  const group = rows.find((c) => c.command === selected) ?? rows[0];
  const command = group?.command;
  if (!command) return null;
  const maxRuns = Math.max(1, ...rows.map((c) => c.runs ?? 0));
  return (
    <PageSplit
      layout="list"
      list={
        <>
          <div className="sticky top-(--page-top) z-10 bg-surface">
            <div className="trace-meta px-4 py-3">
              {plural(rows.length, "command")} shown ·{" "}
              {plural(
                rows.reduce((sum, c) => sum + (c.runs ?? 0), 0),
                "run",
              )}{" "}
              · by frequency
            </div>
            <div className="microlabel flex gap-2 border-t border-edge px-4 py-2">
              <span className="flex-1">Command</span>
              <span className="sm:w-32">Runs</span>
              <span className="hidden sm:block w-32 text-right">Last used</span>
            </div>
          </div>
          {rows.map(({ command: cmd, runs, at }) => (
            <button
              key={cmd}
              className="trace-row font-mono"
              title={cmd}
              aria-pressed={command === cmd}
              onClick={() => select(cmd)}
            >
              <span className="flex items-center gap-2">
                <span className="truncate flex-1">{cmd}</span>
                <span className="trace-meta shrink-0 sm:w-10 text-right tabular-nums">
                  ×{runs}
                </span>
                <span
                  className="hidden sm:block shrink-0 w-20 h-1.5 bg-surface-2"
                  aria-hidden
                >
                  <span
                    className="block h-full bg-accent"
                    style={{ width: `${((runs ?? 0) * 100) / maxRuns}%` }}
                  />
                </span>
                <span
                  className="trace-meta shrink-0 w-32 text-right hidden sm:block"
                  title={fullWhen(at ?? "")}
                >
                  {fmtWhen(at ?? "") || "—"}
                </span>
              </span>
            </button>
          ))}
        </>
      }
    >
      <section
        className="trace-inspector"
        aria-label="Run history"
        key={command}
      >
        <div className="flex items-center justify-between">
          <h2 className="microlabel">
            Run history · {plural(group.runs ?? 0, "run")}
          </h2>
          <CopyButton text={command} />
        </div>
        <pre className="whitespace-pre-wrap wrap-anywhere text-sm text-accent">
          {command}
        </pre>
        <CommandRuns
          key={JSON.stringify([group.runId, filters])}
          group={group}
          filters={filters}
        />
      </section>
    </PageSplit>
  );
}
function CommandRuns({
  group,
  filters,
}: {
  group: CommandRow;
  filters: Filters;
}) {
  const {
    rows,
    error,
    isLoading,
    hasNextPage,
    isFetchingNextPage,
    fetchNextPage,
  } = usePagedList(
    ["commands", "runs", filters, group.runId],
    (offset) =>
      api.commands({
        ...filters,
        same_as: group.runId,
        limit: String(PAGE),
        offset: String(offset),
      }),
    PAGE,
  );
  if (error) return <LoadError error={error} />;
  if (isLoading) return <SkeletonRows rows={3} />;
  return (
    <InspectorPages
      label="runs"
      rows={rows.filter((c) => c.command === group.command)}
      more={
        <LoadMore
          hasNextPage={hasNextPage}
          isFetchingNextPage={isFetchingNextPage}
          onLoadMore={fetchNextPage}
        />
      }
    >
      {(runs) =>
        runs.map((c) => (
          <div key={c.runId} className="space-y-1 border-t border-edge pt-3">
            <div className="flex items-center gap-2 text-sm">
              <AgentDot agent={c.agent} />
              <Link
                className="truncate hover:text-accent"
                title={c.sessionTitle}
                to="/sessions/$agent/$sessionId"
                params={{ agent: c.agent, sessionId: c.sessionId }}
              >
                {c.sessionTitle || c.sessionId.slice(0, 8)}
              </Link>
              <span className="trace-meta ml-auto shrink-0">{c.agent}</span>
            </div>
            <div className="trace-meta flex gap-2">
              <span className="shrink-0" title={fullWhen(c.at ?? "")}>
                {fmtWhen(c.at ?? "") || "—"}
              </span>
              {c.cwd && (
                <span className="truncate" title={c.cwd}>
                  {shortPath(c.cwd)}
                </span>
              )}
            </div>
            <div className="flex items-center gap-3 text-xs">
              <span
                className={c.status === "error" ? "text-warn" : "text-ink-dim"}
              >
                {c.status || "Outcome not recorded"}
              </span>
              <Link
                className="trace-link ml-auto"
                to="/sessions/$agent/$sessionId"
                params={{ agent: c.agent, sessionId: c.sessionId }}
                search={{ tab: "trace", call: c.toolSeq }}
              >
                {c.status === "error"
                  ? "Inspect failed run"
                  : "Inspect in Trace"}
              </Link>
              <Link
                className="trace-link"
                to="/sessions/$agent/$sessionId"
                params={{ agent: c.agent, sessionId: c.sessionId }}
                search={{ tab: "replay", call: c.toolSeq }}
              >
                Replay
              </Link>
            </div>
          </div>
        ))
      }
    </InspectorPages>
  );
}
