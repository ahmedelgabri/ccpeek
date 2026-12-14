import { useEffect, useReducer, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { LiveInspector } from "./session/LiveInspector";
import { LoadMore, usePagedList } from "../paged";
import { Link, useSearch } from "@tanstack/react-router";
import {
  AGENT_COLOR,
  api,
  fmtCount,
  fmtTokens,
  plural,
  shortPath,
  totalTokens,
  type SessionSummary,
} from "../api";
import {
  durationMs,
  fmtDuration,
  fmtWhen,
  fullWhen,
  localDay,
  localTime,
} from "../time";
import {
  AgentChip,
  EmptyNote,
  FilterBar,
  groupRuns,
  inputCls,
  ActivityStrip,
  Sparkline,
  LoadError,
  Loading,
  Money,
  PageHeader,
  pinWhenFits,
  SectionHeading,
  SkeletonRows,
  useSetFilter,
  useSidebar,
  useSlashFocus,
  useUrlText,
} from "../ui";

const PAGE = 100;
const pinActivity = pinWhenFits(0.5);
const ACTIVE = "Active now";
const ACTIVITY_HINT = "Session updated in the last 2 minutes";
const ACTIVE_MS = 2 * 60 * 1000;
type Projects = Awaited<ReturnType<typeof api.projects>>;

function ActivityDot() {
  return (
    <span
      role="img"
      aria-label={ACTIVITY_HINT}
      title={ACTIVITY_HINT}
      className="inline-block size-2 shrink-0 self-center rounded-full bg-accent animate-pulse"
    />
  );
}

function useActivity(sessions: SessionSummary[], projects: Projects) {
  const now = Date.now();
  let nextExpiry = Infinity;
  function active(timestamp?: string) {
    const at = Date.parse(timestamp ?? "");
    if (!(at <= now && now - at < ACTIVE_MS)) return false;
    nextExpiry = Math.min(nextExpiry, at + ACTIVE_MS);
    return true;
  }

  // Split the filtered stream, not a second query, so each session has one
  // row and retains the server's ordering within its section.
  const recent: SessionSummary[] = [];
  const history: SessionSummary[] = [];
  for (const session of sessions) {
    if (active(session.modifiedAt)) recent.push(session);
    else history.push(session);
  }
  const groups = groupRuns(
    history,
    (s) => localDay(s.modifiedAt) || "(no date)",
  );
  if (recent.length) groups.unshift({ key: ACTIVE, items: recent });
  const activeProjects = new Set(
    projects.filter((p) => active(p.lastActive)).map((p) => p.path),
  );

  // A quiet archive sends no event when a session ages out.
  const [, refresh] = useReducer((n) => n + 1, 0);
  useEffect(() => {
    if (!Number.isFinite(nextExpiry)) return undefined;
    const timer = window.setTimeout(
      refresh,
      Math.max(0, nextExpiry - Date.now()),
    );
    return () => window.clearTimeout(timer);
  }, [nextExpiry]);
  return { groups, activeProjects };
}

// The primary surface of the session-centric model: a filterable stream
// grouped by day. Filters live in the URL, so every filtered view is a
// deep link.
export function ProjectsPage() {
  const search = useSearch({ from: "/sessions" });
  const setFilter = useSetFilter("/sessions");
  const agent = search.agent ?? "";
  const project = search.project ?? "";
  const projects = useQuery({
    queryKey: ["sessions", "workspaces"],
    queryFn: api.projects,
  });
  const files = useQuery({
    queryKey: ["sessions", "recent-files", project],
    queryFn: () => api.recentFiles(project),
    enabled: !!project,
  });
  const selected = projects.data?.find((p) => p.path === project);
  const model = search.model ?? "";
  const since = search.since ?? "";
  const until = search.until ?? "";
  const during = search.during ?? "";
  const subagents = search.subagents === "show";

  // The URL is the filter. The box is local so typing stays responsive and
  // only the settled value is pushed — one request and one history write
  // per pause, not per keystroke — but what the list queries is the URL's
  // q, and an external navigation (the Projects link, a heatmap
  // day, the back button) resets the box. Keying the query off the
  // debounced local value instead left the two disagreeing: the address
  // bar said "all sessions" while the list stayed narrowed by text no
  // longer on screen.
  const q = search.q ?? "";
  const [titleInput, setTitleInput] = useUrlText(q, (v) => setFilter({ q: v }));
  const titleBox = useRef<HTMLInputElement>(null);
  useSlashFocus(titleBox);
  const [collapsed, toggle] = useSidebar("ccpeek-project-sidebar");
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
    ["sessions", agent, q, project, model, since, until, during, subagents],
    (offset) =>
      api.sessions({
        agent,
        query: q,
        project,
        model,
        since,
        until,
        during,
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

  const { groups, activeProjects } = useActivity(sessions, projects.data ?? []);
  const activeFilters = [agent, project, model, since, until, during, q].filter(
    Boolean,
  ).length;

  return (
    <div>
      <PageHeader
        title="Projects"
        lede={
          sessions.length > 0 && (
            <span className="font-mono text-meta text-ink-faint tabular-nums">
              {fmtCount(sessions.length)}
              {hasNextPage ? "+" : ""} shown
            </span>
          )
        }
      >
        <button
          className="trace-link hidden xl:inline-flex items-center gap-2"
          aria-controls="project-browser"
          aria-expanded={!collapsed}
          onClick={toggle}
        >
          <svg
            width="16"
            height="16"
            viewBox="0 0 16 16"
            stroke="currentColor"
            fill="none"
            aria-hidden
          >
            <rect x="1" y="2" width="14" height="12" rx="2" />
            <path d="M6 2v12" />
          </svg>
          {collapsed ? "Show" : "Hide"} project sidebar
        </button>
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
      {activeFilters > (selected ? 1 : 0) && (
        <div className="mb-3 flex flex-wrap items-center gap-1.5">
          {project && !selected && (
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
          {during && (
            <FilterPill
              label={`Messages · ${during.replace("..", " – ").replace("T", " ")}${during.includes("T") ? ":00" : ""} UTC`}
              onClear={() => setFilter({ during: "" })}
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
                  during: "",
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

      <div
        className={`grid gap-4 ${collapsed ? "" : "xl:grid-cols-[16rem_minmax(0,1fr)]"}`}
      >
        <ProjectPicker
          collapsed={collapsed}
          project={project}
          projects={projects.data ?? []}
          activeProjects={activeProjects}
          loading={projects.isLoading}
          error={projects.error}
          onChange={(path) => setFilter({ project: path })}
        />
        <div className="min-w-0">
          {selected && (
            <div className="mb-3 flex flex-wrap items-center justify-between gap-3 rounded-card border border-edge bg-surface-1 p-4">
              <div className="flex items-center gap-3 min-w-0 max-w-full">
                <h2 className="truncate font-semibold text-lg">
                  {selected.path.split("/").filter(Boolean).at(-1) ||
                    selected.path}
                </h2>
                <FilterPill
                  label={shortPath(selected.path)}
                  onClear={() => setFilter({ project: "" })}
                />
              </div>
              <span className="trace-meta">
                Project total · {plural(selected.sessions, "session")} ·{" "}
                {selected.usage ? (
                  <>
                    {fmtTokens(totalTokens(selected.usage.tokens))} tokens ·{" "}
                    <Money
                      usd={selected.usage.costUSD}
                      incomplete={selected.usage.hasUnpriced}
                    />
                  </>
                ) : (
                  "No usage recorded"
                )}
              </span>
              <div className="flex w-full flex-wrap items-center gap-3 border-t border-edge pt-2">
                {Object.entries(selected.agents).map(([name, n]) => (
                  <button
                    type="button"
                    className="flex items-center gap-1.5 rounded px-1 text-xs text-ink-dim hover:bg-surface-2 aria-pressed:bg-accent/15"
                    key={name}
                    onClick={() =>
                      setFilter({ agent: agent === name ? "" : name })
                    }
                    aria-pressed={agent === name}
                  >
                    <AgentChip agent={name} />
                    {fmtCount(n)}
                  </button>
                ))}
                <Link
                  className="trace-link ml-auto"
                  to="/artifacts"
                  search={{ project }}
                >
                  Project artifacts
                </Link>
              </div>
              <div
                className="flex w-full gap-0.5 h-2 rounded-sm overflow-hidden"
                aria-hidden
              >
                {Object.entries(selected.agents).map(([name, n]) => (
                  <span
                    key={name}
                    style={{
                      flex: n,
                      background: AGENT_COLOR[name] ?? "var(--color-ink-faint)",
                    }}
                  />
                ))}
              </div>
              {files.error ? (
                <LoadError error={files.error} />
              ) : (
                !!files.data?.length && (
                  <div className="flex w-full flex-wrap items-center gap-x-4 gap-y-1">
                    <span className="microlabel">Recent files</span>
                    {files.data.slice(0, 3).map((f) => (
                      <Link
                        className="trace-link max-w-full truncate bg-surface-2 rounded-sm px-2 py-1"
                        title={f.path}
                        key={f.path}
                        to="/sessions/$agent/$sessionId"
                        params={{ agent: f.agent, sessionId: f.sessionId }}
                        search={{ tab: "files" }}
                      >
                        {f.path.split("/").pop()}
                      </Link>
                    ))}
                  </div>
                )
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
                  <span>Session</span>
                  <span className="text-right">Usage</span>
                </div>
                <span
                  className="w-60 pl-3"
                  title="Position within session when available, otherwise call order"
                >
                  Activity · up to 20 calls
                </span>
              </div>
            )}
            {groups.map(({ key, items }) => {
              const active = key === ACTIVE;
              const count = plural(items.length, "session");
              return (
                <section
                  key={key}
                  ref={active ? pinActivity : undefined}
                  className={active ? "active-sessions" : undefined}
                >
                  {active ? (
                    <h2
                      className="flex items-center gap-2 border-b border-accent/25 bg-accent/10 px-4 py-2 text-sm font-semibold text-accent"
                      title={ACTIVITY_HINT}
                    >
                      <svg
                        aria-hidden="true"
                        viewBox="0 0 24 20"
                        className="h-4 w-5 shrink-0"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="2"
                        strokeLinejoin="round"
                        strokeLinecap="round"
                      >
                        <path d="M1 10h5l3-8 5 16 3-8h6" />
                      </svg>
                      {key}
                      <span className="rounded-full bg-accent/15 px-2 py-0.5 font-mono text-micro font-medium tabular-nums">
                        {count}
                      </span>
                      <span className="ml-auto font-mono text-micro font-normal text-ink-dim">
                        Last 2 min
                      </span>
                    </h2>
                  ) : (
                    <SectionHeading count={count}>{key}</SectionHeading>
                  )}
                  <ul
                    className={
                      active
                        ? "divide-y divide-accent/20"
                        : "divide-y divide-edge overflow-hidden rounded-md border border-edge bg-surface-1"
                    }
                  >
                    {items.map((s) => (
                      <SessionRow
                        key={`${s.agent}/${s.id}`}
                        s={s}
                        dense={dense}
                        active={active}
                      />
                    ))}
                  </ul>
                  {active && <ActivityPreview sessions={items} />}
                </section>
              );
            })}
          </div>

          <LoadMore
            hasNextPage={hasNextPage}
            isFetchingNextPage={isFetchingNextPage}
            onLoadMore={fetchNextPage}
          />
        </div>
      </div>
    </div>
  );
}

function ProjectPicker({
  collapsed,
  project,
  projects,
  activeProjects,
  loading,
  error,
  onChange,
}: {
  collapsed: boolean;
  project: string;
  projects: Projects;
  activeProjects: Set<string>;
  loading: boolean;
  error: unknown;
  onChange: (path: string) => void;
}) {
  const [query, setQuery] = useState("");
  const [open, setOpen] = useState(false);
  const drawer = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    if (!open) return undefined;
    const modal = drawer.current!;
    const desktop = window.matchMedia("(min-width:80rem)");
    function close() {
      modal.close();
    }
    desktop.addEventListener("change", close);
    modal.showModal();
    return () => desktop.removeEventListener("change", close);
  }, [open]);
  const needle = query.trim().toLowerCase();
  const matches = projects.filter(
    (p) =>
      p.path.toLowerCase().includes(needle) ||
      shortPath(p.path).toLowerCase().includes(needle),
  );
  function choose(path: string) {
    onChange(path);
    drawer.current?.close();
    setQuery("");
  }
  const picker = (
    <div
      id="project-picker"
      className="overflow-hidden rounded-card border border-edge bg-surface-1"
    >
      <div className="p-3">
        <div className="microlabel mb-2 flex justify-between">
          <span>Workspace</span>
          <span>7d · ending at last update</span>
        </div>
        <input
          type="search"
          aria-label="Filter projects"
          placeholder="Filter projects…"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          className={"w-full " + inputCls}
        />
      </div>
      <button
        type="button"
        className="trace-row font-semibold"
        aria-pressed={!project}
        onClick={() => choose("")}
      >
        <span className="flex items-center justify-between">
          All projects
          {!loading && !error && (
            <span aria-hidden className="trace-meta">
              {fmtCount(projects.length)}
            </span>
          )}
        </span>
      </button>
      <div className="trace-list overflow-y-auto border-t border-edge max-h-[calc(100dvh-15rem)]">
        {error ? (
          <LoadError error={error} />
        ) : loading ? (
          <SkeletonRows rows={4} />
        ) : !matches.length ? (
          <EmptyNote>No matching projects.</EmptyNote>
        ) : (
          matches.map((p) => (
            <button
              type="button"
              key={p.path}
              className="trace-row"
              aria-pressed={project === p.path}
              onClick={() => choose(p.path)}
            >
              <div className="flex items-center gap-2">
                {activeProjects.has(p.path) && <ActivityDot />}
                <span
                  className="min-w-0 flex-1 truncate font-medium"
                  title={p.path}
                  dir="rtl"
                >
                  <bdi>{shortPath(p.path)}</bdi>
                </span>
                {p.lastActive && (
                  <span
                    className="w-14 shrink-0 text-accent"
                    role="img"
                    aria-label={`Sessions by last update over seven UTC days ending ${p.lastActive.slice(0, 10)}: ${p.daily.join(", ")}`}
                    title={`Sessions by last update · 7 days ending ${p.lastActive.slice(0, 10)} UTC: ${p.daily.join(", ")}`}
                  >
                    <Sparkline values={p.daily} width={56} height={16} />
                  </span>
                )}
              </div>
              <div className="trace-meta mt-1 flex justify-between gap-1">
                <span>{plural(p.sessions, "session")}</span>
                {p.lastActive && (
                  <time dateTime={p.lastActive} title={fmtWhen(p.lastActive)}>
                    {localDay(p.lastActive)}
                  </time>
                )}
              </div>
            </button>
          ))
        )}
      </div>
    </div>
  );
  return (
    <section
      id="project-browser"
      className={`min-w-0 self-start xl:sticky xl:top-20 ${collapsed ? "xl:hidden" : ""}`}
      aria-label="Project browser"
    >
      <button
        type="button"
        className="flex w-full items-center justify-between gap-3 rounded-md border border-edge bg-surface-1 px-3 py-2 text-sm xl:hidden"
        aria-label="Choose project"
        aria-expanded={open}
        aria-controls="project-picker"
        onClick={() => setOpen(!open)}
      >
        <span className="truncate">
          {project ? shortPath(project) : "All projects"}
        </span>
        <span aria-hidden>{open ? "▴" : "▾"}</span>
      </button>
      {open ? (
        <dialog
          ref={drawer}
          aria-label="Projects"
          className="fixed inset-y-0 left-0 m-0 h-dvh max-h-dvh w-80 max-w-[94vw] border-r border-edge bg-surface text-ink p-3 backdrop:bg-black/60"
          onClose={() => setOpen(false)}
          onClick={(e) => {
            if (
              e.target === e.currentTarget &&
              e.clientX > e.currentTarget.getBoundingClientRect().right
            )
              drawer.current?.close();
          }}
        >
          <div className="mb-3 flex justify-between items-center font-semibold">
            Projects
            <button
              className="trace-link p-2"
              onClick={() => drawer.current?.close()}
            >
              Close
            </button>
          </div>
          {picker}
        </dialog>
      ) : (
        <div className="hidden xl:block">{picker}</div>
      )}
    </section>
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

const previewKey = (s: SessionSummary) => s.agent + "/" + s.id;

function ActivityPreview({ sessions }: { sessions: SessionSummary[] }) {
  const [open, toggle] = useState(false);
  const [selected, select] = useState("");
  const pinned = sessions.find((s) => previewKey(s) === selected);
  const current = pinned ?? sessions[0];
  return (
    <div className="border-t border-accent/20">
      <div className="flex items-center gap-3 px-4 py-2 text-xs">
        <button
          className="trace-link shrink-0"
          aria-expanded={open}
          onClick={() => toggle(!open)}
        >
          {open ? "Close preview" : "Preview activity"}
        </button>
        {open && (
          <select
            aria-label="Preview session"
            className="min-w-0 rounded border border-edge bg-surface-1 px-2 py-1"
            value={pinned ? selected : ""}
            onChange={(e) => select(e.target.value)}
          >
            <option value="">Follow newest</option>
            {sessions.map((s) => (
              <option key={previewKey(s)} value={previewKey(s)}>
                {s.title || s.id}
              </option>
            ))}
          </select>
        )}
      </div>
      {open && <LiveInspector key={previewKey(current)} session={current} />}
    </div>
  );
}

function SessionRow({
  s,
  dense,
  active,
}: {
  s: SessionSummary;
  dense: boolean;
  active: boolean;
}) {
  const tokens = totalTokens(s.tokens);
  const span = durationMs(s);
  return (
    <li className="flex items-stretch">
      <Link
        to="/sessions/$agent/$sessionId"
        params={{ agent: s.agent, sessionId: s.id }}
        className={`block min-w-0 flex-1 border-l-2 border-transparent px-4 transition-colors hover:border-accent hover:bg-surface-2/40 ${
          dense ? "py-1.5" : "py-2.5"
        }`}
      >
        <div className="session-columns">
          <span
            title={fullWhen(s.modifiedAt)}
            className="shrink-0 font-mono text-meta text-ink-faint tabular-nums"
          >
            {localTime(s.modifiedAt)}
            {!dense && span !== null && (
              <span
                className="block text-xs"
                title={`Started ${fullWhen(s.createdAt)}`}
              >
                {fmtDuration(span)}
              </span>
            )}
          </span>
          <span
            className={`min-w-0 max-sm:col-span-2 max-sm:row-start-1 ${dense ? "flex items-center gap-2" : "space-y-1"}`}
          >
            {dense && (
              <span className="inline-flex shrink-0 max-sm:order-last max-sm:ml-auto">
                <AgentChip agent={s.agent} />
              </span>
            )}
            <span className="flex min-w-0 items-baseline gap-2">
              {active && <ActivityDot />}
              {s.parentId && (
                <span
                  title={`Subagent of ${s.parentId}`}
                  className="max-w-24 truncate font-mono text-meta text-ink-faint"
                >
                  ↳ {s.subagentType || "subagent"}
                </span>
              )}
              <span
                className="min-w-0 truncate text-sm font-medium"
                title={s.title}
              >
                {s.title || <span className="text-ink-faint">(untitled)</span>}
              </span>
              {(s.subagentCount ?? 0) > 0 && (
                <span className="shrink-0 font-mono text-meta text-ink-faint tabular-nums">
                  +{plural(s.subagentCount ?? 0, "subagent")}
                </span>
              )}
            </span>
            {!dense && (
              <span className="trace-meta flex min-w-0 items-center gap-2">
                <AgentChip agent={s.agent} />
                <span className="truncate" title={s.cwd}>
                  {shortPath(s.cwd)}
                </span>
                {s.gitBranch && (
                  <span
                    className="hidden truncate text-ink-faint sm:block"
                    title={s.gitBranch}
                  >
                    ⎇ {s.gitBranch}
                  </span>
                )}
              </span>
            )}
          </span>
          <span className="trace-meta text-right tabular-nums">
            <span className="block">{plural(s.messages, "message")}</span>
            <span className="flex flex-wrap justify-end gap-x-2">
              <span title={tokens.toLocaleString()}>
                {fmtTokens(tokens)} {tokens === 1 ? "token" : "tokens"}
              </span>
              <Money
                usd={s.costUSD}
                incomplete={(s.unpricedTokens ?? 0) > 0}
                title={`$${s.costUSDExact}`}
                className="font-semibold"
              />
            </span>
          </span>
        </div>
      </Link>
      <div className="flex shrink-0 flex-col items-end justify-center gap-1 px-2 py-1 xl:w-60">
        {s.toolCalls > 0 && (
          <Link
            to="/sessions/$agent/$sessionId"
            params={{ agent: s.agent, sessionId: s.id }}
            search={{ tab: "trace" }}
            aria-label={`Trace: ${s.title || s.id}`}
            className="flex shrink-0 items-center font-mono text-xs text-accent hover:bg-accent/10"
          >
            <span className="mr-3 hidden lg:block">
              <ActivityStrip
                kinds={s.recentTools}
                positions={s.recentToolPositions}
              />
            </span>
            Trace →
          </Link>
        )}
        <div className="trace-meta flex flex-col items-end gap-1 lg:flex-row lg:gap-3">
          {s.toolCalls > 0 && <span>{plural(s.toolCalls, "tool")}</span>}
          <Link
            className="font-mono text-xs text-ink-faint hover:text-accent"
            aria-label={`Compare: ${s.title || s.id}`}
            to="/compare"
            search={{ a: s.agent + "|" + s.id }}
          >
            Compare
          </Link>
        </div>
      </div>
    </li>
  );
}
