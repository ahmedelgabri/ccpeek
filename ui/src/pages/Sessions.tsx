import { useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { LoadMore, usePagedList } from "../paged";
import { Link, useSearch } from "@tanstack/react-router";
import {
  api,
  fmtCount,
  fmtTokens,
  plural,
  shortPath,
  totalTokens,
  type SessionSummary,
} from "../api";
import { fullWhen, localDay, localTime } from "../time";
import {
  AgentChip,
  EmptyNote,
  FilterBar,
  groupRuns,
  inputCls,
  ActivityStrip,
  LoadError,
  Loading,
  Money,
  PageHeader,
  SectionHeading,
  SkeletonRows,
  useSetFilter,
  useSlashFocus,
  useUrlText,
} from "../ui";

const PAGE = 100;

// The primary surface of the session-centric model: a filterable stream
// grouped by day. Filters live in the URL, so every filtered view is a
// deep link.
export function SessionsPage() {
  const search = useSearch({ from: "/sessions" });
  const setFilter = useSetFilter("/sessions");
  const agent = search.agent ?? "";
  const project = search.project ?? "";
  const model = search.model ?? "";
  const since = search.since ?? "";
  const until = search.until ?? "";
  const subagents = search.subagents === "show";

  // The URL is the filter. The box is local so typing stays responsive and
  // only the settled value is pushed — one request and one history write
  // per pause, not per keystroke — but what the list queries is the URL's
  // q, and an external navigation (the sidebar's Sessions link, a heatmap
  // day, the back button) resets the box. Keying the query off the
  // debounced local value instead left the two disagreeing: the address
  // bar said "all sessions" while the list stayed narrowed by text no
  // longer on screen.
  const q = search.q ?? "";
  const [titleInput, setTitleInput] = useUrlText(q, (v) => setFilter({ q: v }));
  const titleBox = useRef<HTMLInputElement>(null);
  useSlashFocus(titleBox);
  const [dense, setDense] = useState(false);

  // Offset pages of a fixed size: a growing single limit would silently
  // stop at the server's cap and hide everything past it.
  const {
    rows: sessions,
    isLoading,
    error,
    hasNextPage,
    isFetchingNextPage,
    fetchNextPage,
  } = usePagedList(
    ["sessions", agent, q, project, model, since, until, subagents],
    (offset) =>
      api.sessions({
        agent,
        query: q,
        project,
        model,
        since,
        until,
        subagents: subagents ? "true" : "",
        activity: "true",
        limit: String(PAGE),
        offset: String(offset),
      }),
    PAGE,
  );
  // Model options come from the model rollup, same source as Usage.
  const modelRows = useQuery({
    queryKey: ["usage", "model-options"],
    queryFn: () => api.usage({ group: "model" }),
  });
  const models = (modelRows.data ?? [])
    .map((r) => r.group)
    .filter((m) => m !== "");

  // Grouped by LOCAL day: the server orders by instant, and a local day
  // key stays contiguous under that order, so headings read as the days
  // the user actually worked rather than UTC's idea of them.
  const groups = groupRuns(
    sessions,
    (s) => localDay(s.modifiedAt) || "(no date)",
  );
  const activeFilters = [agent, project, model, since, until, q].filter(
    Boolean,
  ).length;

  return (
    <div>
      <PageHeader
        title="Sessions"
        lede={
          sessions.length > 0 && (
            <span className="font-mono text-meta text-ink-faint tabular-nums">
              {fmtCount(sessions.length)}
              {hasNextPage ? "+" : ""} shown
            </span>
          )
        }
      >
        <FilterBar
          since={since}
          until={until}
          onRange={(sv, uv) => setFilter({ since: sv, until: uv })}
          agent={agent}
          onAgent={(v) => setFilter({ agent: v })}
          model={model}
          models={models}
          onModel={(v) => setFilter({ model: v })}
        >
          <input
            ref={titleBox}
            value={titleInput}
            onChange={(e) => setTitleInput(e.target.value)}
            placeholder="Filter by title…"
            aria-label="Filter by title"
            title="Press / to focus"
            className={`w-56 ${inputCls}`}
          />
          <button
            type="button"
            onClick={() => setDense((v) => !v)}
            aria-pressed={dense}
            title="Toggle compact rows"
            className={`rounded-md border border-edge px-2 py-1.5 font-mono text-xs transition-colors hover:border-edge-strong ${
              dense ? "bg-surface-2 text-ink" : "text-ink-dim"
            }`}
          >
            compact
          </button>
          <button
            type="button"
            onClick={() => setFilter({ subagents: subagents ? "" : "show" })}
            aria-pressed={subagents}
            title="Subagent sessions are listed under their parent; show them here too"
            className={`rounded-md border border-edge px-2 py-1.5 font-mono text-xs transition-colors hover:border-edge-strong ${
              subagents ? "bg-surface-2 text-ink" : "text-ink-dim"
            }`}
          >
            subagents
          </button>
        </FilterBar>
      </PageHeader>

      {/* Active filters are visible and individually removable. The
          workspace pill was the only one that showed at all, so a date
          range or model narrowed the list with nothing on screen saying
          so. */}
      {activeFilters > 0 && (
        <div className="mb-3 flex flex-wrap items-center gap-1.5">
          {project && (
            <FilterPill
              label={shortPath(project)}
              onClear={() => setFilter({ project: "" })}
            />
          )}
          {agent && (
            <FilterPill
              label={agent}
              onClear={() => setFilter({ agent: "" })}
            />
          )}
          {model && (
            <FilterPill
              label={model}
              onClear={() => setFilter({ model: "" })}
            />
          )}
          {(since || until) && (
            <FilterPill
              label={`${since || "…"} → ${until || "…"}`}
              onClear={() => setFilter({ since: "", until: "" })}
            />
          )}
          {q && (
            <FilterPill
              label={`“${q}”`}
              onClear={() => {
                setTitleInput("");
                setFilter({ q: "" });
              }}
            />
          )}
          {activeFilters > 1 && (
            <button
              type="button"
              onClick={() => {
                setTitleInput("");
                setFilter({
                  project: "",
                  agent: "",
                  model: "",
                  since: "",
                  until: "",
                  q: "",
                });
              }}
              className="font-mono text-meta text-ink-faint hover:text-ink"
            >
              clear all
            </button>
          )}
        </div>
      )}

      {error && <LoadError error={error} />}
      {isLoading && (
        <Loading label="Loading sessions…">
          <SkeletonRows rows={8} />
        </Loading>
      )}
      {!isLoading && !error && sessions.length === 0 && (
        <EmptyNote
          hint={
            activeFilters > 0
              ? "Try widening the date range or clearing a filter."
              : undefined
          }
        >
          No sessions match.
        </EmptyNote>
      )}

      <div className="space-y-3">
        {groups.length > 0 && (
          <div
            aria-hidden
            className="microlabel hidden items-center border-y border-edge py-2 xl:flex"
          >
            <div className="session-columns flex-1 px-4">
              <span>Updated</span>
              <span>Agent</span>
              <span>Session</span>
              <span>Project</span>
              <span className="text-right">Messages</span>
              <span className="text-right">Tools</span>
              <span className="text-right">Tokens</span>
              <span className="text-right">Cost</span>
            </div>
            <span className="w-60 pl-3">Recent calls</span>
          </div>
        )}
        {groups.map((g) => (
          <section key={g.key}>
            <SectionHeading count={plural(g.items.length, "session")}>
              {g.key}
            </SectionHeading>
            <ul className="divide-y divide-edge overflow-hidden rounded-md border border-edge">
              {g.items.map((s) => (
                <SessionRow
                  key={`${s.agent}/${s.id}`}
                  s={s}
                  dense={dense}
                  columns
                />
              ))}
            </ul>
          </section>
        ))}
      </div>

      <LoadMore
        hasNextPage={hasNextPage}
        isFetchingNextPage={isFetchingNextPage}
        onLoadMore={fetchNextPage}
      />
    </div>
  );
}

function FilterPill({
  label,
  onClear,
}: {
  label: string;
  onClear: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onClear}
      title="Remove this filter"
      className="inline-flex max-w-64 items-center gap-1.5 rounded border border-edge bg-surface-2/60 px-2 py-0.5 font-mono text-meta text-ink-dim transition-colors hover:border-edge-strong hover:text-ink"
    >
      <span className="truncate">{label}</span>
      <span aria-hidden>✕</span>
      <span className="sr-only">Remove filter</span>
    </button>
  );
}

export function SessionRow({
  s,
  dense,
  columns = false,
}: {
  columns?: boolean;
  s: SessionSummary;
  dense: boolean;
}) {
  const tokens = totalTokens(s.tokens);
  return (
    <li className="flex items-stretch bg-surface-1">
      <Link
        to="/sessions/$agent/$sessionId"
        params={{ agent: s.agent, sessionId: s.id }}
        className={`block min-w-0 flex-1 border-l-2 border-transparent px-4 transition-colors hover:border-accent hover:bg-surface-2/40 ${
          dense ? "py-1.5" : "py-2.5"
        }`}
      >
        <div
          className={`flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 sm:flex-nowrap sm:gap-3 ${columns ? "session-columns" : ""}`}
        >
          <span
            title={fullWhen(s.modifiedAt)}
            className="shrink-0 font-mono text-meta text-ink-faint tabular-nums"
          >
            {localTime(s.modifiedAt)}
          </span>
          <span className="shrink-0">
            <AgentChip agent={s.agent} />
          </span>
          <span className="order-last flex min-w-0 basis-full items-baseline gap-2 sm:order-none sm:flex-1">
            {s.parentId && (
              <span
                title={`Subagent of ${s.parentId}`}
                className="max-w-24 truncate font-mono text-meta text-ink-faint"
              >
                ↳ {s.subagentType || "subagent"}
              </span>
            )}
            <span className="min-w-0 flex-1 truncate text-sm font-medium">
              {s.title || <span className="text-ink-faint">(untitled)</span>}
            </span>
            {(s.subagentCount ?? 0) > 0 && (
              <span className="shrink-0 font-mono text-meta text-ink-faint tabular-nums">
                +{plural(s.subagentCount ?? 0, "subagent")}
              </span>
            )}
          </span>
          {columns && (
            <>
              <span
                className="trace-meta hidden min-w-0 truncate xl:block"
                title={s.cwd}
              >
                {shortPath(s.cwd)}
                {!dense && s.gitBranch && (
                  <span className="block truncate text-ink-faint">
                    ⎇ {s.gitBranch}
                  </span>
                )}
              </span>
              {[
                fmtCount(s.messages),
                fmtCount(s.toolCalls),
                fmtTokens(tokens),
              ].map((value, i) => (
                <span
                  className="trace-meta hidden text-right tabular-nums xl:block"
                  key={i}
                >
                  {value}
                </span>
              ))}
            </>
          )}
          {dense && (
            <span className="hidden shrink-0 font-mono text-meta text-ink-faint tabular-nums sm:inline xl:hidden">
              {fmtCount(s.messages)} msgs · {fmtTokens(tokens)} tok
            </span>
          )}
          <Money
            usd={s.costUSD}
            incomplete={(s.unpricedTokens ?? 0) > 0}
            className="shrink-0 text-right text-sm max-sm:ml-auto"
            title={`$${s.costUSDExact}`}
          />
        </div>
        {!dense && (
          <div
            className={`mt-1 flex min-w-0 flex-wrap items-baseline gap-x-3 gap-y-1 font-mono sm:flex-nowrap text-meta text-ink-faint ${columns ? "xl:hidden" : ""}`}
          >
            <span className="min-w-0 truncate max-sm:flex-1">
              {shortPath(s.cwd)}
            </span>
            {s.gitBranch && (
              <span className="min-w-0 truncate max-sm:flex-1">
                ⎇ {s.gitBranch}
              </span>
            )}
            <span className="shrink-0 basis-full tabular-nums sm:ml-auto sm:basis-auto">
              {fmtCount(s.messages)} msgs · {fmtCount(s.toolCalls)} tools ·{" "}
              {fmtTokens(tokens)} tok
            </span>
          </div>
        )}
      </Link>
      {s.toolCalls > 0 ? (
        <Link
          to="/sessions/$agent/$sessionId"
          params={{ agent: s.agent, sessionId: s.id }}
          search={{ tab: "trace" }}
          aria-label={`Trace: ${s.title || s.id}`}
          className={`flex shrink-0 items-center px-3 font-mono text-xs text-accent hover:bg-accent/10 ${columns ? "xl:w-60" : ""}`}
        >
          <span className="mr-3 hidden lg:block">
            <ActivityStrip kinds={s.recentTools} />
          </span>
          Trace →
        </Link>
      ) : (
        columns && (
          <span className="trace-meta hidden w-60 self-center px-3 xl:block">
            —
          </span>
        )
      )}
    </li>
  );
}
