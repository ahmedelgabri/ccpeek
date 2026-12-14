import { lazy, Suspense, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import type { TimelineRange } from "../StackedTimeline";
import { Link, useSearch } from "@tanstack/react-router";
import {
  AGENT_COLOR,
  api,
  fmtCount,
  fmtCost,
  fmtCostExact,
  fmtTokens,
  parityApi,
  shortPath,
  totalTokens,
  type UsageRow,
} from "../api";
import {
  EmptyNote,
  FilterBar,
  LoadError,
  Loading,
  Money,
  PageHeader,
  Panel,
  Segmented,
  SkeletonRows,
  useSetFilter,
  useTooltip,
} from "../ui";

// Lazy so echarts ships as its own chunk, loaded only on this page.
const CostTimeline = lazy(() =>
  import("../CostTimeline").then((m) => ({ default: m.CostTimeline })),
);

const GROUPS = ["day", "model", "project", "agent", "blocks"] as const;
type Group = (typeof GROUPS)[number];

// A ?group= from the URL is any string until proven otherwise.
const isGroup = (v: string | undefined): v is Group =>
  GROUPS.some((g) => g === v);

// pivotSearch builds the /sessions filter for a usage row: the row's own
// dimension plus every filter already active on this page, so drilling
// down never widens the scope.
function pivotSearch(
  group: string,
  value: string,
  active: {
    agent: string;
    model: string;
    since: string;
    until: string;
  },
): Record<string, string> {
  const search: Record<string, string> = {};
  if (active.agent) search.agent = active.agent;
  if (active.model) search.model = active.model;
  if (active.since) search.since = active.since;
  if (active.until) search.until = active.until;
  switch (group) {
    case "day":
      search.since = value;
      search.until = value;
      break;
    case "agent":
      search.agent = value;
      break;
    case "model":
      search.model = value;
      break;
    case "project":
      search.project = value;
      break;
  }
  return search;
}

function sourceCost(usd: number) {
  return usd === 0 ? "$0.00" : fmtCost(usd);
}

/** groupLabel renders a rollup key for reading. Project keys are absolute
 *  paths, and the table printed them raw while the chart beside it showed
 *  the same row shortened — two spellings of one workspace, one above the
 *  other. */
function groupLabel(group: string, value: string): string {
  return group === "project" ? shortPath(value) : value;
}

// useSorted is the sortable-table state machine: click a column to sort
// by it, click again to reverse. `values` maps each sort key to the field
// it reads, so one comparator (numeric where both sides are numbers,
// locale-aware otherwise) serves every table. SortableTH is already
// generic over the key type, so the two tables here share both halves.
function useSorted<T, K extends string>(
  rows: T[],
  values: Record<K, (row: T) => number | string>,
) {
  const [sort, setSort] = useState<{ key: K; desc: boolean } | null>(null);
  const toggleSort = (key: K) =>
    setSort((prev) =>
      prev?.key === key ? { key, desc: !prev.desc } : { key, desc: true },
    );
  const sorted = useMemo(() => {
    if (!sort) return rows;
    const value = values[sort.key];
    return rows.toSorted((a, b) => {
      const av = value(a);
      const bv = value(b);
      const cmp =
        typeof av === "number" && typeof bv === "number"
          ? av - bv
          : String(av).localeCompare(String(bv));
      return sort.desc ? -cmp : cmp;
    });
  }, [rows, sort, values]);
  return { sorted, sort, toggleSort };
}

type SortKey = "group" | "sessions" | "tokens" | "cacheRead" | "cost";

const SORT_VALUE: Record<
  SortKey,
  (r: import("../api").UsageRow) => number | string
> = {
  group: (r) => r.group,
  sessions: (r) => r.sessions,
  tokens: (r) => totalTokens(r.tokens),
  cacheRead: (r) => r.tokens.cacheRead,
  cost: (r) => r.costUSD,
};

// Cost explorer: one persistent timeline over the active filters, and one
// table beneath it whose grouping the reader chooses. The grouping used to
// swap the CHART too — three different graphs appearing and disappearing
// under one control — which meant the page never held still and the
// single-category cases rendered a 270px panel to show one number that
// was already in the row below.
export function UsagePage() {
  // Grouping and filters live in the URL: "our Codex spend last month,
  // grouped by project" is a view worth sending to somebody, and it was
  // the one data view whose state could not leave the tab. The pivot links
  // OUT of the table already produced URL-encoded /sessions views; this is
  // the same promise kept on the way in.
  const search = useSearch({ from: "/usage" });
  const setFilter = useSetFilter("/usage");
  const group: Group = isGroup(search.group) ? search.group : "day";
  const [range, setRange] = useState<TimelineRange | null>(null);
  const since = range?.since ?? search.since ?? "";
  const until = range?.until ?? search.until ?? "";
  const agent = search.agent ?? "";
  const model = search.model ?? "";
  const isBlocks = group === "blocks";

  // "day" is the default and stays out of the URL.
  const setGroup = (g: Group) => setFilter({ group: g === "day" ? "" : g });

  // No limit: usage is an aggregate surface and the server returns all
  // groups by default, so the page total, charts, and CSV are complete
  // by construction (the old fixed 1000 silently truncated past it).
  const { data, isLoading, error } = useQuery({
    queryKey: ["usage", group, since, until, agent, model],
    queryFn: () =>
      api.usage({
        group,
        since,
        until,
        agent,
        model,
      }),
    enabled: !isBlocks,
    placeholderData: (prev) => prev,
  });
  // Model options come from the unfiltered model rollup.
  const modelRows = useQuery({
    queryKey: ["usage", "model-options"],
    queryFn: () => api.usage({ group: "model" }),
  });
  // Blocks support the agent filter (dates/models don't apply to the
  // rolling 5h windows and are hidden on that tab).
  const blocks = useQuery({
    queryKey: ["blocks", agent],
    queryFn: () => parityApi.blocks(36, agent),
    enabled: isBlocks,
  });
  const rows = useMemo(() => data ?? [], [data]);

  // The headline total is the sum of WHAT IS ON SCREEN. It used to come
  // from the rollup query alone, which is disabled on the blocks view but
  // keeps its placeholder data — so the header showed the previous
  // grouping's total above a table that added up to something else.
  const blockRows = blocks.data ?? [];
  const total = isBlocks
    ? blockRows.reduce((acc, b) => acc + b.costUSD, 0)
    : rows.reduce((acc, r) => acc + r.costUSD, 0);
  const anyIncomplete = isBlocks
    ? blockRows.some((b) => (b.unpricedTokens ?? 0) > 0)
    : rows.some((r) => r.hasUnpriced);

  const unpriced = isBlocks
    ? blockRows.reduce((n, b) => n + (b.unpricedTokens ?? 0), 0)
    : rows.reduce(
        (n, r) =>
          n + (r.unpricedTokenTypes ? totalTokens(r.unpricedTokenTypes) : 0),
        0,
      );
  const unknown =
    !isBlocks && rows.some((r) => r.hasUnpriced && !r.unpricedTokenTypes);
  const shown = isBlocks ? blockRows : rows;
  const reported = shown.reduce((sum, r) => sum + r.costReportedUSD, 0);
  const estimated = shown.reduce((sum, r) => sum + r.costEstimatedUSD, 0);
  const tokens = shown.reduce((sum, r) => sum + totalTokens(r.tokens), 0);
  const models = (modelRows.data ?? [])
    .map((r) => r.group)
    .filter((m) => m !== "");

  return (
    <div>
      <PageHeader
        title="Usage"
        lede={
          <span className="flex items-baseline gap-1.5">
            <Money usd={total} incomplete={anyIncomplete} className="text-sm" />
            <span className="font-mono text-meta text-ink-faint">
              {isBlocks ? "across shown windows" : "over the current filters"}
            </span>
          </span>
        }
      >
        <FilterBar
          since={isBlocks ? undefined : (search.since ?? "")}
          until={isBlocks ? undefined : (search.until ?? "")}
          onRange={
            isBlocks
              ? undefined
              : (sv, uv) => setFilter({ since: sv, until: uv })
          }
          agent={agent}
          onAgent={(v) => setFilter({ agent: v })}
          model={isBlocks ? undefined : model}
          models={isBlocks ? undefined : models}
          onModel={isBlocks ? undefined : (v) => setFilter({ model: v })}
        />
      </PageHeader>

      <div
        className={isBlocks || !shown.length ? "mb-4" : "instrument mb-4"}
        data-layout="summary"
      >
        {shown.length > 0 && (
          <section
            aria-label="Cost sources"
            className="instrument-readout trace-meta flex flex-col justify-center"
          >
            <div>
              <h2 className="microlabel">Known cost</h2>
              <Money
                usd={total}
                incomplete={anyIncomplete}
                className="block my-1 text-4xl tracking-tight"
              />
              <span>{fmtTokens(tokens)} tokens</span>
            </div>
            <div className="grid gap-3">
              <div className="flex justify-between gap-2">
                <span>Reported</span>
                <strong
                  title={fmtCostExact(reported)}
                  className="text-ink font-normal"
                >
                  {sourceCost(reported)}
                </strong>
              </div>
              <div className="flex justify-between gap-2">
                <span>Estimated</span>
                <strong
                  title={fmtCostExact(estimated)}
                  className="text-ink font-normal"
                >
                  {sourceCost(estimated)}
                </strong>
              </div>
              {anyIncomplete && (
                <span className="text-warn">
                  {unknown
                    ? "Some tokens are unpriced"
                    : `${unpriced.toLocaleString("en-US")} unpriced tokens`}
                </span>
              )}
            </div>
            {total > 0 && (
              <CostSplit reported={reported} estimated={estimated} />
            )}
          </section>
        )}
        {/* Blocks are rolling 5-hour windows; a daily timeline says nothing
          about them, and the date filters are hidden there for the same
          reason. Rendering it anyway cost five whole-history day rollups
          (one request per agent) for a chart nobody reads. */}
        {!isBlocks && (
          <Suspense fallback={null}>
            <CostTimeline
              range={range}
              onRange={setRange}
              since={search.since ?? ""}
              until={search.until ?? ""}
              agent={agent}
              model={model}
            />
          </Suspense>
        )}
      </div>
      <Panel
        label={isBlocks ? "Rolling 5-hour windows" : `Grouped by ${group}`}
        action={
          <div className="flex flex-wrap items-center gap-3">
            {!isBlocks && <CostSplitLegend />}
            <Segmented
              label="Group usage by"
              value={group}
              options={GROUPS.map((g) => ({ value: g, label: g }))}
              onChange={setGroup}
            />
          </div>
        }
      >
        {isBlocks ? (
          <BlocksTable
            blocks={blockRows}
            loading={blocks.isLoading}
            error={blocks.error}
          />
        ) : (
          <>
            {error && (
              <div className="px-3 py-3">
                <LoadError error={error} />
              </div>
            )}
            {isLoading && (
              <Loading label="Loading usage…">
                <SkeletonRows rows={6} />
              </Loading>
            )}
            {!isLoading && !error && rows.length === 0 && (
              <EmptyNote>No usage in this range.</EmptyNote>
            )}
            {rows.length > 0 && (
              <UsageTable
                rows={rows}
                group={group}
                filters={{ agent, model, since, until }}
              />
            )}
          </>
        )}
      </Panel>
    </div>
  );
}

// UsageTable owns the sort and the hover tooltip. Both used to live on
// the page, so pointing at a cost bar re-rendered the whole surface —
// the filter bar and the lazily-loaded ECharts timeline — on every mouse
// move across the table.
function UsageTable({
  rows: unsorted,
  group,
  filters,
}: {
  rows: UsageRow[];
  group: Group;
  filters: {
    agent: string;
    model: string;
    since: string;
    until: string;
  };
}) {
  // Sorting: null keeps the server order (day desc / cost desc); a click
  // cycles asc↔desc per column.
  const { sorted: rows, sort, toggleSort } = useSorted(unsorted, SORT_VALUE);
  const maxCost = Math.max(...rows.map((r) => r.costUSD), 0.000001);
  const tooltip = useTooltip();
  const { agent, model, since, until } = filters;
  return (
    <>
      <div className="overflow-x-auto">
        <table className="w-full text-sm">
          <thead className="border-b border-edge bg-surface-2 text-left">
            <tr>
              <SortableTH
                label={group}
                k="group"
                sort={sort}
                onSort={toggleSort}
              />
              <SortableTH
                label="sessions"
                k="sessions"
                sort={sort}
                onSort={toggleSort}
                right
              />
              <SortableTH
                label="tokens"
                k="tokens"
                sort={sort}
                onSort={toggleSort}
                right
              />
              <SortableTH
                label="cache read"
                k="cacheRead"
                sort={sort}
                onSort={toggleSort}
                right
              />
              <th className="microlabel text-right px-3">Reported</th>
              <th className="microlabel text-right px-3">Estimated</th>
              <SortableTH
                label="known cost"
                k="cost"
                sort={sort}
                onSort={toggleSort}
                right
              />
              {/* The reported/estimated split is a legend, and a
                  legend is not a column heading — it lives in the
                  panel header now. */}
              <th className="w-1/5 px-4 py-2 microlabel">cost split</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-edge bg-surface-1">
            {rows.map((r) => (
              <tr key={r.group || "(none)"}>
                <td className="px-4 py-2 font-mono text-xs">
                  {!r.group ? (
                    <span className="text-ink-dim">(no {group})</span>
                  ) : (
                    <Link
                      to="/sessions"
                      search={pivotSearch(group, r.group, {
                        agent,
                        model,
                        since,
                        until,
                      })}
                      title={`Sessions matching this row (and the active filters)\n${r.group}`}
                      className={
                        group === "agent"
                          ? "series-key hover:underline"
                          : "hover:text-accent"
                      }
                      style={
                        group === "agent"
                          ? { color: AGENT_COLOR[r.group] }
                          : undefined
                      }
                    >
                      {groupLabel(group, r.group)}
                    </Link>
                  )}
                  {r.hasUnpriced && (
                    <span
                      className="ml-2 text-warn"
                      title="Contains tokens without a resolvable rate"
                    >
                      ●
                    </span>
                  )}
                </td>
                <td className="px-4 py-2 text-right font-mono text-xs tabular-nums">
                  {fmtCount(r.sessions)}
                </td>
                <td className="px-4 py-2 text-right font-mono text-xs tabular-nums">
                  {fmtTokens(totalTokens(r.tokens))}
                </td>
                <td className="px-4 py-2 text-right font-mono text-xs text-ink-dim tabular-nums">
                  {fmtTokens(r.tokens.cacheRead)}
                </td>
                <td
                  className="trace-meta px-3 text-right tabular-nums"
                  title={r.costReportedUSDExact + " USD"}
                >
                  {sourceCost(r.costReportedUSD)}
                </td>
                <td
                  className="trace-meta px-3 text-right tabular-nums"
                  title={r.costEstimatedUSDExact + " USD"}
                >
                  {sourceCost(r.costEstimatedUSD)}
                </td>
                <td className="px-4 py-2 text-right font-semibold">
                  <Money
                    usd={r.costUSD}
                    incomplete={Boolean(r.hasUnpriced)}
                    className="text-xs"
                    title={`${r.costUSDExact} USD · reported $${r.costReportedUSDExact} · estimated $${r.costEstimatedUSDExact}`}
                  />
                </td>
                <td
                  className="px-4 py-2"
                  tabIndex={0}
                  {...tooltip.bind(
                    <>
                      <span className="text-ink">
                        {groupLabel(group, r.group) || group}
                      </span>
                      <br />
                      exact ${r.costUSDExact}
                      <br />
                      reported ${r.costReportedUSDExact}
                      <br />
                      estimated ${r.costEstimatedUSDExact}
                    </>,
                  )}
                >
                  <CostSplit
                    reported={r.costReportedUSD}
                    estimated={r.costEstimatedUSD}
                    maximum={maxCost}
                  />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {tooltip.node}
    </>
  );
}

// Cost source is independent of the agent colors in the daily stack.
function CostSplit({
  reported,
  estimated,
  maximum = reported + estimated,
}: {
  reported: number;
  estimated: number;
  maximum?: number;
}) {
  const total = reported + estimated;
  if (!total) return null;
  return (
    <div
      aria-hidden
      className="flex h-2 gap-px rounded-sm overflow-hidden"
      style={{ width: `${Math.max(1, (100 * total) / maximum)}%` }}
    >
      {reported > 0 && (
        <span className="bg-ink-dim" style={{ flex: reported / total }} />
      )}
      {estimated > 0 && (
        <span className="cost-estimated" style={{ flex: estimated / total }} />
      )}
    </div>
  );
}

function CostSplitLegend() {
  return (
    <span className="inline-flex items-center gap-1.5 font-mono text-micro text-ink-faint">
      Cost sources
      <span className="inline-block h-2 w-2 rounded-[2px] bg-ink-dim" />
      reported
      <span className="ml-1 inline-block h-2 w-2 rounded-[2px] cost-estimated" />
      estimated
    </span>
  );
}

function SortableTH<K extends string>({
  label,
  k,
  sort,
  onSort,
  right,
}: {
  label: string;
  k: K;
  sort: { key: K; desc: boolean } | null;
  onSort: (k: K) => void;
  right?: boolean;
}) {
  const active = sort?.key === k;
  return (
    <th
      aria-sort={active ? (sort.desc ? "descending" : "ascending") : undefined}
      className={`px-4 py-2 ${right ? "text-right" : ""}`}
    >
      <button
        type="button"
        onClick={() => onSort(k)}
        className={`microlabel inline-flex items-center gap-1 hover:text-ink ${
          active ? "text-ink" : ""
        }`}
      >
        {label}
        {/* Only the active column carries a marker: a triangle on every
            heading is five pieces of chrome saying nothing. */}
        {active && <span aria-hidden>{sort.desc ? "▼" : "▲"}</span>}
      </button>
    </th>
  );
}

type BlockSortKey = "window" | "sessions" | "tokens" | "cost";

const BLOCK_SORT_VALUE: Record<
  BlockSortKey,
  (b: import("../api").BlockRow) => number | string
> = {
  window: (b) => b.start,
  sessions: (b) => b.sessions,
  tokens: (b) => totalTokens(b.tokens),
  cost: (b) => b.costUSD,
};

function BlocksTable({
  blocks,
  loading,
  error,
}: {
  blocks: import("../api").BlockRow[];
  loading: boolean;
  error?: unknown;
}) {
  const { sorted, sort, toggleSort } = useSorted(blocks, BLOCK_SORT_VALUE);

  if (loading) return <SkeletonRows rows={5} />;
  // A failed window rollup is not a quiet month.
  if (blocks.length === 0)
    return <EmptyNote error={error}>No usage recorded yet.</EmptyNote>;
  const maxTokens = Math.max(...blocks.map((b) => totalTokens(b.tokens)), 1);
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-sm">
        <thead className="border-b border-edge bg-surface-2 text-left">
          <tr>
            <SortableTH
              label="5h window (UTC)"
              k="window"
              sort={sort}
              onSort={toggleSort}
            />
            <SortableTH
              label="sessions"
              k="sessions"
              sort={sort}
              onSort={toggleSort}
              right
            />
            <SortableTH
              label="tokens"
              k="tokens"
              sort={sort}
              onSort={toggleSort}
              right
            />
            <SortableTH
              label="cost"
              k="cost"
              sort={sort}
              onSort={toggleSort}
              right
            />
            {/* The bar scales by TOKENS. It used to sit unlabelled beside
                the cost column, where the only available reading was that
                it showed cost — which it never did. */}
            <th className="w-1/3 px-4 py-2 microlabel">token share</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-edge bg-surface-1">
          {sorted.map((b) => (
            <tr key={b.start} className={b.active ? "bg-surface-2/50" : ""}>
              <td className="px-4 py-2 font-mono text-xs">
                {b.start.slice(0, 16).replace("T", " ")} – {b.end.slice(11, 16)}
                {b.active && (
                  <span className="ml-2 rounded bg-ok/20 px-1.5 text-ok">
                    active
                  </span>
                )}
                {(b.unpricedTokens ?? 0) > 0 && (
                  <span
                    className="ml-2 text-warn"
                    title="Contains tokens without a resolvable rate"
                  >
                    ●
                  </span>
                )}
              </td>
              <td className="px-4 py-2 text-right font-mono text-xs tabular-nums">
                {fmtCount(b.sessions)}
              </td>
              <td className="px-4 py-2 text-right font-mono text-xs tabular-nums">
                {fmtTokens(totalTokens(b.tokens))}
              </td>
              <td className="px-4 py-2 text-right">
                <Money
                  usd={b.costUSD}
                  incomplete={(b.unpricedTokens ?? 0) > 0}
                  className="text-xs"
                  title={`${b.costUSDExact} USD`}
                />
              </td>
              <td className="px-4 py-2">
                <div
                  className="h-2 rounded bg-accent/70"
                  title={`${fmtTokens(totalTokens(b.tokens))} tokens`}
                  style={{
                    width: `${Math.max((totalTokens(b.tokens) / maxTokens) * 100, 1)}%`,
                  }}
                />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
