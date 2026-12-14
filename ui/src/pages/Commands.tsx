import { useRef, useState } from "react";
import { LoadMore, usePagedList } from "../paged";
import { Link, useSearch } from "@tanstack/react-router";
import { api, shortPath, type CommandRow } from "../api";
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
  const [grouped, setGrouped] = useState(false);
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
    ["commands", q, agent, since, until],
    (offset) =>
      api.commands({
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
            aria-pressed={grouped}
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

      {grouped && <CommandGroups rows={rows} />}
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

function CommandGroups({ rows }: { rows: CommandRow[] }) {
  const [selected, select] = useState("");
  const groups = new Map<string, CommandRow[]>();
  for (const row of rows) {
    const runs = groups.get(row.command);
    if (runs) runs.push(row);
    else groups.set(row.command, [row]);
  }
  const command = groups.has(selected) ? selected : rows[0]?.command;
  if (!command) return null;
  return (
    <div className="trace-split">
      <div className="trace-list">
        <div className="microlabel p-3">
          {groups.size} commands · {rows.length} loaded runs
        </div>
        {[...groups].map(([cmd, runs]) => (
          <button
            key={cmd}
            className="trace-row flex items-center gap-2 font-mono"
            aria-pressed={command === cmd}
            onClick={() => select(cmd)}
          >
            <span className="truncate">{cmd}</span>
            <span className="trace-meta ml-auto">×{runs.length}</span>
          </button>
        ))}
      </div>
      <section className="trace-inspector" aria-label="Run history">
        <div className="flex items-center justify-between">
          <h2 className="microlabel">Run history</h2>
          <CopyButton text={command} />
        </div>
        <pre className="max-h-60 overflow-auto whitespace-pre-wrap text-data">
          {command}
        </pre>
        {groups.get(command)?.map((c) => (
          <Link
            className="block border-t border-edge pt-3 hover:text-accent"
            key={JSON.stringify([c.agent, c.sessionId, c.toolSeq])}
            to="/sessions/$agent/$sessionId"
            params={{ agent: c.agent, sessionId: c.sessionId }}
            search={{ tab: "trace", call: c.toolSeq }}
          >
            <div className="flex flex-wrap gap-2 text-sm">
              <AgentDot agent={c.agent} />
              {c.agent} · {c.sessionId.slice(0, 8)}
              <span className="trace-meta ml-auto">
                {fmtWhen(c.at ?? "")} ↗
              </span>
            </div>
            {c.cwd && <div className="trace-meta mt-1">{shortPath(c.cwd)}</div>}
          </Link>
        ))}
      </section>
    </div>
  );
}
