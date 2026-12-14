import { ActivityStrip } from "../ui";
import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useSearch } from "@tanstack/react-router";
import {
  api,
  clipPath,
  fmtCost,
  fmtCount,
  fmtTokens,
  plural,
  shortPath,
  totalTokens,
  type DayActivity,
  type ActivityWeek,
} from "../api";
import { fmtWhen, fullWhen, todayUTC, utcDay } from "../time";
import { ErrorPanel } from "../ErrorState";
import {
  AgentChip,
  AgentDot,
  ChartPanel,
  heatRamp,
  HeatLegend,
  Code,
  EmptyNote,
  KindBars,
  Money,
  PageHeader,
  Panel,
  Sparkline,
  Segmented,
  useChartWidth,
  useSetFilter,
  StatTile,
  useTooltip,
} from "../ui";

export function OverviewPage() {
  const { week, year } = useSearch({ from: "/" });
  const setFilter = useSetFilter("/");
  const hourly = useQuery({
    queryKey: ["stats", "hourly", week],
    enabled: !!week,
    queryFn: () => api.hourly(week === "latest" ? "" : (week ?? "")),
  });
  const stats = useQuery({
    queryKey: ["stats"],
    queryFn: api.stats,
  });
  const recent = useQuery({
    queryKey: ["sessions", "recent"],
    queryFn: () => api.sessions({ limit: "18", activity: "true" }),
  });
  // Workspaces ranked by spend, not by session count: "where does the
  // money go" is the question this panel is on the page to answer, and a
  // count answers a different one. /stats has no cost per workspace, so
  // the project rollup — the same source Usage uses — supplies it.
  // Limited: the panel shows eight, and the server already orders project
  // groups by cost desc. Unlimited, this fetched every workspace ever
  // indexed to display eight of them. Nine because at most one group is
  // the blank "no workspace" bucket the panel filters out.
  const byProject = useQuery({
    queryKey: ["usage", "project"],
    queryFn: () => api.usage({ group: "project", limit: "9" }),
  });

  // Give the three preloaded responses a chance to paint together, but
  // never delay navigation or keyboard shortcuts while the archive opens.
  const loading = stats.isLoading || recent.isLoading || byProject.isLoading;
  const [showPartial, setShowPartial] = useState(false);
  useEffect(() => {
    if (!loading) return undefined;
    const timer = window.setTimeout(() => setShowPartial(true), 100);
    return () => window.clearTimeout(timer);
  }, [loading]);
  if (!week && loading && !showPartial) return null;
  const st = stats.data;
  // Archive-wide counts can take longer than either list. Keep the
  // independent panels usable while the totals load or if they fail.
  if (st?.sessions === 0 && !recent.data?.length) return <FirstRun />;

  const rows = week ? hourly.data?.recent : recent.data;
  const changeWeek = (value: string) => setFilter({ week: value });
  const days = st?.activity ?? [];
  const years = [...new Set(days.map((d) => d.day.slice(0, 4)))];
  const selected = year && years.includes(year) ? year : years.at(-1);
  const position = selected ? years.indexOf(selected) : -1;
  const last30 = lastDays(days, 30);

  return (
    <div className="space-y-4">
      <PageHeader
        title="Overview"
        lede={
          week ? (
            "Hourly activity · UTC"
          ) : st ? (
            <span className="font-mono text-meta text-ink-faint">
              {days.length > 0 && `${days[0].day} – ${days.at(-1)?.day} UTC`}
            </span>
          ) : (
            stats.isLoading && (
              <span role="status" className="trace-meta">
                Loading archive totals…
              </span>
            )
          )
        }
      >
        <div className="ml-auto flex flex-wrap items-center gap-4">
          <Segmented
            label="Overview period"
            value={week ? "week" : "all"}
            options={[
              { value: "all", label: "Overall" },
              { value: "week", label: "By hour" },
            ]}
            onChange={(v) => changeWeek(v === "week" ? "latest" : "")}
          />
          <Link className="trace-link" to="/sessions">
            Browse projects
          </Link>
          <Link className="trace-link" to="/find">
            Search archive
          </Link>
        </div>
      </PageHeader>
      {week &&
        (hourly.error ? (
          <ErrorPanel error={hourly.error} scope="hourly activity" />
        ) : hourly.data ? (
          <Hourly week={hourly.data} onChange={changeWeek} />
        ) : (
          <p role="status">Loading hourly activity…</p>
        ))}
      {!week && !st && stats.error && (
        <ErrorPanel error={stats.error} scope="archive statistics" />
      )}
      {!week && st && (
        <ChartPanel
          label="Sessions by day · UTC"
          controls={
            selected && (
              <div className="ml-auto flex items-center gap-2">
                <button
                  type="button"
                  className="trace-link p-1 disabled:opacity-30"
                  aria-label="Previous year"
                  disabled={position <= 0}
                  onClick={() => setFilter({ year: years[position - 1] })}
                >
                  ←
                </button>
                <select
                  aria-label="Activity year"
                  className="rounded-control bg-surface-2 px-2 py-1 font-mono text-sm"
                  value={selected}
                  onChange={(e) => setFilter({ year: e.target.value })}
                >
                  {years.map((y) => (
                    <option key={y}>{y}</option>
                  ))}
                </select>
                <button
                  type="button"
                  className="trace-link p-1 disabled:opacity-30"
                  aria-label="Next year"
                  disabled={position >= years.length - 1}
                  onClick={() => setFilter({ year: years[position + 1] })}
                >
                  →
                </button>
              </div>
            )
          }
          summaryLabel="All-time totals"
          summary={
            <>
              <StatTile
                label="Sessions"
                value={fmtCount(st.sessions)}
                to="/sessions"
                detail={plural(st.messages, "message")}
                spark={<Sparkline values={last30.map((d) => d.sessions)} />}
              />
              <StatTile
                label="Projects"
                value={fmtCount(st.projects)}
                to="/sessions"
                detail={plural(st.agents?.length ?? 0, "agent")}
              />
              <StatTile
                label="Tokens"
                value={fmtTokens(st.tokens)}
                detail={plural(st.toolCalls, "tool call")}
                to="/usage"
              />
              <StatTile
                label="Known cost"
                value={
                  <Money
                    usd={st.costUSD}
                    incomplete={(st.unpricedTokens ?? 0) > 0}
                    title={`$${st.costUSDExact}`}
                  />
                }
                detail={`${fmtCost(st.costMonthUSD, (st.costMonthUnpricedTokens ?? 0) > 0)} this month`}
                to="/usage"
                spark={<Sparkline values={last30.map((d) => d.costUSD)} />}
              />
            </>
          }
          footer={
            <>
              <Link to="/commands" className="hover:text-accent">
                {plural(st.commands, "command")}
              </Link>
              <Link to="/artifacts" className="hover:text-accent">
                {plural(st.artifacts, "artifact")}
              </Link>
              <Link
                to="/scan"
                className={st.scanFindings ? "text-warn" : "hover:text-accent"}
              >
                {plural(st.scanFindings, "scan finding")}
              </Link>
            </>
          }
        >
          {selected ? (
            <Heatmap
              key={selected}
              year={Number(selected)}
              days={days.filter((d) => d.day.startsWith(selected + "-"))}
            />
          ) : (
            <EmptyNote>No dated activity.</EmptyNote>
          )}
        </ChartPanel>
      )}

      <div className={week ? "" : "grid gap-4 xl:grid-cols-5"}>
        <Panel
          label={
            week
              ? "Sessions with messages this week · full session totals"
              : "Latest sessions"
          }
          className="xl:col-span-3"
        >
          {(week ? hourly : recent).isLoading ? (
            <p className="trace-meta px-3 py-3">Loading sessions…</p>
          ) : !rows?.length ? (
            <EmptyNote error={week ? hourly.error : recent.error}>
              {week ? "No sessions in this week." : "No sessions yet."}
            </EmptyNote>
          ) : (
            <ul className="divide-y divide-edge">
              {rows.map((s) => (
                <li key={`${s.agent}/${s.id}`} className="flex items-stretch">
                  <Link
                    to="/sessions/$agent/$sessionId"
                    params={{ agent: s.agent, sessionId: s.id }}
                    className="block min-w-0 flex-1 px-3 py-2 transition-colors hover:bg-surface-2/40"
                  >
                    {/* min-w-0 on the flex child is what lets `truncate`
                        actually truncate. Without it the title kept its
                        full intrinsic width and pushed the page's
                        min-content out to 1222px — a horizontal scrollbar
                        on every viewport below xl (854px of overflow at
                        390px wide). */}
                    <div className="flex min-w-0 items-baseline gap-2">
                      <AgentDot agent={s.agent} />
                      <span className="min-w-0 flex-1 truncate text-sm">
                        {s.title || (
                          <span className="text-ink-faint">(untitled)</span>
                        )}
                      </span>
                      <Money
                        usd={s.costUSD}
                        incomplete={(s.unpricedTokens ?? 0) > 0}
                        className="shrink-0 text-xs"
                        title={`$${s.costUSDExact}`}
                      />
                    </div>
                    <div className="mt-0.5 flex min-w-0 gap-3 font-mono text-meta text-ink-faint">
                      <span title={fullWhen(s.modifiedAt)} className="shrink-0">
                        {fmtWhen(s.modifiedAt)}
                      </span>
                      <span className="min-w-0 flex-1 truncate">
                        {shortPath(s.cwd)}
                      </span>
                      <span className="shrink-0 tabular-nums">
                        {fmtCount(s.messages)} msgs ·{" "}
                        {fmtTokens(totalTokens(s.tokens))} tok
                      </span>
                    </div>
                  </Link>
                  {s.toolCalls > 0 && (
                    <Link
                      className="trace-link flex items-center gap-2 px-2 hover:bg-accent/10"
                      aria-label={`Trace: ${s.title || s.id}`}
                      to="/sessions/$agent/$sessionId"
                      params={{ agent: s.agent, sessionId: s.id }}
                      search={{ tab: "trace" }}
                    >
                      <span className="hidden lg:block">
                        <ActivityStrip
                          kinds={s.recentTools}
                          positions={s.recentToolPositions}
                        />
                      </span>
                      ↗
                    </Link>
                  )}
                </li>
              ))}
            </ul>
          )}
        </Panel>

        {!week && (
          <div className="min-w-0 space-y-4 xl:col-span-2">
            {st && (
              <>
                <Panel label="Agents">
                  {(st.agents ?? []).length === 0 ? (
                    <EmptyNote>No agents detected.</EmptyNote>
                  ) : (
                    <table className="w-full text-sm">
                      <tbody className="divide-y divide-edge">
                        {(st.agents ?? []).map((a) => (
                          <tr key={a.agent}>
                            <td className="px-3 py-1.5">
                              <Link
                                to="/sessions"
                                search={{ agent: a.agent }}
                                className="hover:text-accent"
                              >
                                <AgentChip agent={a.agent} />
                              </Link>
                            </td>
                            <td className="px-2 py-1.5 text-right font-mono text-xs text-ink-dim tabular-nums">
                              {fmtCount(a.sessions)} sess
                            </td>
                            <td className="px-2 py-1.5 text-right font-mono text-xs text-ink-dim tabular-nums">
                              {fmtTokens(a.tokens)} tok
                            </td>
                            <td className="px-3 py-1.5 text-right">
                              <Money
                                usd={a.costUSD}
                                incomplete={(a.unpricedTokens ?? 0) > 0}
                                className="text-xs"
                                title={`$${a.costUSDExact ?? a.costUSD}`}
                              />
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  )}
                </Panel>

                <Panel label="Tool calls by kind">
                  <KindBars
                    items={(st.toolKinds ?? []).map((k) => ({
                      label: k.kind,
                      count: k.count,
                    }))}
                    fmt={fmtCount}
                  />
                </Panel>
              </>
            )}
            <Panel label="Workspaces by cost">
              <WorkspacesByCost
                rows={byProject.data ?? []}
                loading={byProject.isLoading}
                error={byProject.error}
              />
            </Panel>

            {/* Demoted from a full-width panel at the foot of the page: file
              edits read as noise without their session around them, and
              the session's own Files tab is where they have that
              context. The newest few stay here as a way in. */}
            {st && (
              <Panel label="Recent file edits">
                {(st.recentFiles ?? []).length === 0 ? (
                  <EmptyNote>No file edits recorded.</EmptyNote>
                ) : (
                  <ul className="divide-y divide-edge">
                    {(st.recentFiles ?? []).slice(0, 8).map((f) => (
                      <li key={`${f.agent}/${f.sessionId}/${f.path}/${f.at}`}>
                        <Link
                          to="/sessions/$agent/$sessionId"
                          params={{ agent: f.agent, sessionId: f.sessionId }}
                          search={{ tab: "files" }}
                          className="flex min-w-0 items-baseline gap-2 px-3 py-1.5 transition-colors hover:bg-surface-2/40"
                        >
                          <AgentDot agent={f.agent} />
                          {/* Left-clipped: a file path differentiates at its
                          tail, so cutting the end would leave a column of
                          identical "internal/handle…" rows. */}
                          <span
                            className="min-w-0 flex-1 truncate font-mono text-xs"
                            title={shortPath(f.path)}
                          >
                            {clipPath(f.path, 34)}
                          </span>
                          <span className="shrink-0 rounded bg-surface-2 px-1.5 font-mono text-micro text-ink-faint">
                            {f.kind.replace("file_", "")}
                          </span>
                        </Link>
                      </li>
                    ))}
                  </ul>
                )}
              </Panel>
            )}
          </div>
        )}
      </div>
    </div>
  );
}

const hourlyLink = (during: string) => ({ during, subagents: "show" });

function Hourly({
  week: w,
  onChange,
}: {
  week: ActivityWeek;
  onChange: (until: string) => void;
}) {
  const max = Math.max(1, ...w.hours.flat());
  const day = (offset: number) =>
    utcDay(new Date(Date.parse(w.since) + offset * 86400000));
  const total = w.hours.flat().reduce((a, b) => a + b, 0);
  return (
    <ChartPanel
      label="Messages per hour · UTC"
      controls={
        <>
          {" "}
          <span className="trace-meta">
            {w.since} – {w.until}
          </span>
          <div className="ml-auto flex items-center gap-3">
            <button
              className="trace-link"
              aria-label="Previous week"
              onClick={() => onChange(day(-1))}
            >
              ←
            </button>
            <label className="trace-meta">
              Week ending{" "}
              <input
                className="rounded border border-edge px-2 py-1 text-ink"
                type="date"
                value={w.until}
                onChange={(e) => e.target.value && onChange(e.target.value)}
              />
            </label>
            <button
              className="trace-link"
              aria-label="Next week"
              onClick={() => onChange(day(13))}
            >
              →
            </button>
            <button className="trace-link" onClick={() => onChange("latest")}>
              Latest
            </button>
          </div>
        </>
      }
      summaryLabel="Week totals"
      summary={
        <>
          {" "}
          <StatTile label="Sessions" value={fmtCount(w.sessions)} />
          <StatTile label="Projects" value={fmtCount(w.projects)} />
          <StatTile label="Tokens" value={fmtTokens(w.tokens)} />
          <StatTile
            label="Known cost"
            value={<Money usd={w.costUSD} incomplete={w.unpricedTokens > 0} />}
          />
        </>
      }
    >
      <div className="overflow-auto">
        <div
          className="grid min-w-[32rem] gap-1"
          style={{ gridTemplateColumns: "3.5rem repeat(24,minmax(0,1fr))" }}
        >
          {w.hours.map((hours, i) => {
            const date = day(i);
            return (
              <div key={date} className="contents">
                {hours.some(Boolean) ? (
                  <Link
                    className="trace-link"
                    to="/sessions"
                    title={date}
                    search={hourlyLink(date)}
                  >
                    {date.slice(5)}
                  </Link>
                ) : (
                  <span className="trace-meta">{date.slice(5)}</span>
                )}
                {hours.map((n, h) => {
                  if (!n)
                    return <span key={h} className="rounded-sm bg-surface-2" />;
                  const hour = String(h).padStart(2, "0");
                  const label = `${date} ${hour}:00 UTC: ${plural(n, "message")}`;
                  return (
                    <Link
                      key={h}
                      to="/sessions"
                      search={hourlyLink(date + "T" + hour)}
                      title={label}
                      aria-label={label}
                      className="rounded-sm hover:ring-1 hover:ring-accent"
                      style={{
                        backgroundColor: `color-mix(in srgb,var(--color-accent) ${25 + 75 * Math.sqrt(n / max)}%,var(--color-surface-2))`,
                      }}
                    />
                  );
                })}
              </div>
            );
          })}
          <span />
          {w.hours[0].map((_, h) => (
            <span
              key={h}
              className="text-center font-mono text-micro text-ink-faint"
            >
              {h % 4 === 0 || h === 23 ? h : ""}
            </span>
          ))}
        </div>
        <div className="trace-meta mt-3 flex flex-wrap justify-between gap-2">
          <span>
            {plural(total, "timestamped message")} · including subagents
          </span>
          <Link
            className="trace-link"
            to="/sessions"
            search={hourlyLink(w.since + ".." + w.until)}
          >
            All matching sessions →
          </Link>
        </div>
      </div>
    </ChartPanel>
  );
}

// lastDays zero-fills a run of days back from today (UTC, the calendar the
// API's activity days are keyed by), so a series of N points is genuinely
// the last N days.
//
// The tiles used to spark `activity.slice(-30)`, and the server only sends
// rows for days that HAVE sessions — so thirty scattered working days
// across a year rendered as thirty adjacent points, drawing a dense recent
// trend out of a sparse one. Idle days are part of the trend.
function lastDays(days: DayActivity[], n: number): DayActivity[] {
  const byDay = new Map(days.map((d) => [d.day, d]));
  const today = todayUTC();
  return Array.from({ length: n }, (_, i) => {
    const day = utcDay(new Date(today - (n - 1 - i) * DAY_MS));
    return (
      byDay.get(day) ?? { day, sessions: 0, updatedSessions: 0, costUSD: 0 }
    );
  });
}

// FirstRun replaces the dashboard when the index is empty: it says where
// ccpeek looked and what to do about it, instead of showing six zeroes.
function FirstRun() {
  return (
    <div>
      <PageHeader title="Overview" />
      <Panel label="Nothing indexed yet">
        <div className="max-w-prose space-y-3 px-4 py-5 text-sm text-ink-dim">
          <p className="text-ink">
            ccpeek did not find any coding-agent history to index.
          </p>
          <p>
            It looks for Claude Code in <Code>~/.claude</Code>, Pi in{" "}
            <Code>~/.pi/agent</Code>, Codex CLI in <Code>~/.codex</Code>,
            OpenCode in <Code>~/.local/share/opencode</Code>, and Cursor in{" "}
            <Code>~/.cursor</Code>.
          </p>
          <p>
            If your history lives elsewhere, point ccpeek at it with{" "}
            <Code>--claude-dir</Code> or the matching environment variable (
            <Code>PI_CODING_AGENT_DIR</Code>, <Code>CODEX_HOME</Code>,{" "}
            <Code>OPENCODE_DATA_DIR</Code>, <Code>CCPEEK_CURSOR_DIR</Code>),
            then restart with <Code>--rebuild</Code>.
          </p>
          <p className="text-ink-faint">
            Indexing runs in the background — if it is still working, this page
            fills in on its own.
          </p>
        </div>
      </Panel>
    </div>
  );
}

function WorkspacesByCost({
  rows,
  loading,
  error,
}: {
  rows: import("../api").UsageRow[];
  loading: boolean;
  error?: unknown;
}) {
  if (loading)
    return <p className="px-3 py-3 text-meta text-ink-faint">Loading…</p>;
  // Server order is already cost desc; only the blank bucket is dropped.
  const top = rows.filter((r) => r.group).slice(0, 8);
  // "No workspaces recorded" is a claim about the archive, so it is only
  // made when the archive actually answered.
  if (top.length === 0)
    return <EmptyNote error={error}>No workspaces recorded.</EmptyNote>;
  const max = Math.max(...top.map((r) => r.costUSD), Number.EPSILON);
  return (
    <ul className="divide-y divide-edge">
      {top.map((r) => (
        <li key={r.group}>
          <Link
            to="/sessions"
            search={{ project: r.group }}
            className="flex min-w-0 items-baseline gap-2 px-3 py-1.5 transition-colors hover:bg-surface-2/40"
          >
            <span className="min-w-0 flex-1 truncate font-mono text-xs">
              {shortPath(r.group)}
            </span>
            <span
              aria-hidden
              className="hidden h-1.5 w-16 shrink-0 overflow-hidden rounded-sm bg-surface-2 sm:block"
            >
              <span
                className="block h-full rounded-sm bg-accent/70"
                style={{ width: `${Math.max((r.costUSD / max) * 100, 2)}%` }}
              />
            </span>
            <Money
              usd={r.costUSD}
              incomplete={Boolean(r.hasUnpriced)}
              className="shrink-0 text-meta"
              title={`$${r.costUSDExact}`}
            />
          </Link>
        </li>
      ))}
    </ul>
  );
}

// Heatmap draws the GitHub-style activity grid as plain SVG: a
// sequential single-hue ramp (accent at four opacity steps — magnitude,
// not identity), no chart library needed.
//
// Days with activity are LINKS to that day's sessions. That is what makes
// the grid keyboard-reachable and screen-reader-legible — 364 mouse-only
// <rect>s exposed their figures to pointer users and nobody else — and it
// turns the most obvious gesture on a heatmap, "what happened there", into
// something the grid can actually answer.
const CELL = 13;
const GAP = 3;
const DAY_MS = 24 * 60 * 60 * 1000;
const MONTHS = [
  "Jan",
  "Feb",
  "Mar",
  "Apr",
  "May",
  "Jun",
  "Jul",
  "Aug",
  "Sep",
  "Oct",
  "Nov",
  "Dec",
];
const FILL = heatRamp("accent");

function Heatmap({ days, year }: { days: DayActivity[]; year: number }) {
  const tooltip = useTooltip();
  const { box, width: available } = useChartWidth();
  const byDay = new Map(days.map((d) => [d.day, d]));

  const first = Date.UTC(year, 0, 1);
  const end = Date.UTC(year + 1, 0, 1);
  const today = todayUTC();
  // Monday starts the first column, even when it belongs to December.
  const offset = (new Date(first).getUTCDay() + 6) % 7;
  const weeks = Math.ceil(((end - first) / DAY_MS + offset) / 7);
  const weekOf = (t: number) => Math.floor(((t - first) / DAY_MS + offset) / 7);
  const cells = [];
  for (let t = first; t < end && t <= today; t += DAY_MS) {
    const day = utcDay(new Date(t));
    cells.push({
      day,
      week: weekOf(t),
      dow: ((t - first) / DAY_MS + offset) % 7,
      d: byDay.get(day),
    });
  }
  const max = Math.max(...days.map((d) => d.updatedSessions), 1);
  // sqrt scaling: one 40-session outlier must not flatten normal days
  // into the faintest step.
  const level = (n: number) =>
    n === 0 ? 0 : Math.min(4, Math.ceil(Math.sqrt(n / max) * 4));

  const monthLabels = MONTHS.map((label, m) => ({
    label,
    week: weekOf(Date.UTC(year, m, 1)),
  }));
  const GUTTER = 30;
  const HEADER = 17;
  const rowHeight = HEADER + 7 * (CELL + GAP);
  // Start the second row on the Monday of July's first week so a
  // narrow chart keeps all twelve months and each date appears once.
  const split = available < 640 ? monthLabels[6].week : weeks;
  const width = GUTTER + Math.max(split, weeks - split) * (CELL + GAP);
  const height = split === weeks ? rowHeight : rowHeight * 2 + 10;
  const x = (week: number) =>
    GUTTER + (week < split ? week : week - split) * (CELL + GAP);
  const y = (week: number) => (week < split ? 0 : rowHeight + 10);
  return (
    <div>
      <div ref={box}>
        <svg
          viewBox={`0 0 ${width} ${height}`}
          className="block w-full"
          role="group"
          aria-label={`Daily session activity, ${year}`}
        >
          {monthLabels.map((m) => (
            <text
              key={`${m.week}-${m.label}`}
              x={x(m.week)}
              y={y(m.week) + 11}
              className="fill-ink-faint font-mono"
              fontSize={11}
            >
              {m.label}
            </text>
          ))}
          {(split === weeks ? [0] : [0, split]).map((week) => (
            <g
              key={week}
              transform={`translate(0 ${y(week)})`}
              className="fill-ink-faint font-mono"
              fontSize={11}
            >
              {["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"].map(
                (label, i) => (
                  <text key={label} y={HEADER + i * (CELL + GAP) + CELL - 2}>
                    {label}
                  </text>
                ),
              )}
            </g>
          ))}
          {cells.map((c) => {
            const n = c.d?.updatedSessions ?? 0;
            const incomplete = (c.d?.unpricedTokens ?? 0) > 0;
            const label = `${c.day}: ${plural(n, "session")}${
              c.d && c.d.costUSD > 0 ? `, ${fmtCost(c.d.costUSD)}` : ""
            }${incomplete ? ", incomplete cost coverage" : ""}`;
            const rect = (
              <rect
                x={x(c.week)}
                y={y(c.week) + HEADER + c.dow * (CELL + GAP)}
                width={CELL}
                height={CELL}
                rx={2}
                fill={FILL[level(n)]}
                stroke={incomplete ? "var(--color-warn)" : undefined}
                strokeWidth={incomplete ? 2 : undefined}
              />
            );
            const tip = (
              <>
                <span className="text-ink">{c.day}</span>
                <span className="text-ink-faint"> UTC</span>
                <br />
                {plural(n, "session")}
                {c.d && c.d.costUSD > 0 && (
                  <>
                    {" · "}
                    <span className="text-ink">{fmtCost(c.d.costUSD)}</span>
                  </>
                )}
                {incomplete && (
                  <>
                    <br />
                    <span className="text-warn">incomplete cost coverage</span>
                  </>
                )}
              </>
            );
            // A day with spend but no update has no matching session link.
            if (n === 0)
              return (
                <g key={c.day}>
                  {c.d && <title>{label}</title>}
                  {rect}
                </g>
              );
            return (
              <Link
                key={c.day}
                to="/sessions"
                search={{ since: c.day, until: c.day, subagents: "show" }}
                aria-label={label}
                className="outline-offset-2"
                {...tooltip.bind(tip)}
              >
                {rect}
              </Link>
            );
          })}
        </svg>
      </div>
      <div className="mt-2 flex flex-wrap items-center gap-1.5 font-mono text-micro text-ink-faint">
        <span className="mr-auto">
          {plural(
            days.reduce((a, d) => a + d.updatedSessions, 0),
            "session",
          )}{" "}
          last updated in {year} ·{" "}
          {plural(
            days.filter((d) => d.updatedSessions > 0).length,
            "active day",
          )}
        </span>
        <HeatLegend colors={FILL} />
      </div>
      {tooltip.node}
    </div>
  );
}
