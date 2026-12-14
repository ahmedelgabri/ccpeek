import {
  createRootRoute,
  createRoute,
  createRouter,
  lazyRouteComponent,
  Link,
  Outlet,
  useLocation,
  useNavigate,
  useSearch,
} from "@tanstack/react-router";
import {
  Suspense,
  useCallback,
  useEffect,
  useState,
  type ReactNode,
} from "react";
import { useQuery } from "@tanstack/react-query";
import { OverviewPage } from "./pages/Overview";
import { Palette } from "./Palette";
import { NAV } from "./nav";
import { ErrorBoundary, ErrorPanel } from "./ErrorState";
import { useThemePref, type ThemePref } from "./theme";
import {
  Loading,
  PALETTE_KEY,
  SkeletonRows,
  isApple,
  openPalette,
  useKeyShortcut,
} from "./ui";
import type { ArchiveStatus } from "./api";

// Keep Overview eager so the landing route renders without an extra chunk
// waterfall; lazy-load secondary routes via TanStack Router's lazyRouteComponent
// so chunks preload before navigation commits and the previous route never
// lingers in the DOM after the URL changes.
const LivePage = lazyRouteComponent(
  () => import("./pages/Archive"),
  "LivePage",
);
const ProjectsPage = lazyRouteComponent(
  () => import("./pages/Archive"),
  "ProjectsPage",
);
const FindPage = lazyRouteComponent(() => import("./pages/Find"), "FindPage");
const SessionsPage = lazyRouteComponent(
  () => import("./pages/Sessions"),
  "SessionsPage",
);
const SessionDetailPage = lazyRouteComponent(
  () => import("./pages/SessionDetail"),
  "SessionDetailPage",
);
const CommandsPage = lazyRouteComponent(
  () => import("./pages/Commands"),
  "CommandsPage",
);
const UsagePage = lazyRouteComponent(
  () => import("./pages/Usage"),
  "UsagePage",
);
const ArtifactsPage = lazyRouteComponent(
  () => import("./pages/Artifacts"),
  "ArtifactsPage",
);
const ArtifactDetailPage = lazyRouteComponent(
  () => import("./pages/ArtifactDetail"),
  "ArtifactDetailPage",
);
const ScanPage = lazyRouteComponent(() => import("./pages/Scan"), "ScanPage");
const ComparePage = lazyRouteComponent(
  () => import("./pages/Compare"),
  "ComparePage",
);
const InsightsPage = lazyRouteComponent(
  () => import("./pages/Insights"),
  "InsightsPage",
);

// The health endpoint's terminal state for a pass that gave up. Both the
// v1 import and the bootstrap index are read against it, in three places.
const FAILED = "failed";

// ArchiveContent waits for the database to open before mounting data pages.
// The startup banner shows while initialization and indexing run; the
// UI is up immediately (serve-first startup), pages fill in live as data
// lands (SSE notifies fire during the pass), and the banner carries the
// real counter so the wait never looks hung. It also surfaces a failed
// v1 import: the server retries on every start, but until one succeeds
// the failure must stay visible, not vanish into a startup log line.
function ArchiveContent({ children }: { children: ReactNode }) {
  const { data, isError, refetch } = useQuery({
    queryKey: ["health"],
    queryFn: async () => {
      const res = await fetch("/api/v1/health");
      if (!res.ok) throw new Error(`Health check failed (${res.status})`);
      const body: {
        data?: {
          indexing?: boolean;
          initializing?: boolean;
          progress?: { agent: string; seen: number; changed: number };
          v1Import?: { state: string; error?: string };
          bootstrap?: { state: string; error?: string };
          archive?: ArchiveStatus;
        };
      } = await res.json();
      if (!body.data) throw new Error("Missing archive health status");
      return body.data;
    },
    // Unknown health and transport failures must retry without window focus.
    // Once health is known, poll only while progress can arrive: a failed pass holds
    // indexing=true until a restart, and 1.5s polls against that state
    // would spin forever for no news. A durable running row may belong to
    // another process or an interrupted pass; poll until a writer finishes
    // or recovers it, since that process cannot send this server's SSE events.
    refetchInterval: (query) =>
      !query.state.data ||
      query.state.status === "error" ||
      query.state.data.archive?.lastRun?.status === "running" ||
      (query.state.data.indexing &&
        query.state.data.bootstrap?.state !== FAILED)
        ? 1500
        : false,
  });
  const importFailed = data?.v1Import?.state === FAILED;
  // indexing stays true after a FAILED pass (readiness is held), but no
  // progress is coming until a restart retries it — an indefinite
  // "indexing…" banner would be a lie.
  const indexFailed = data?.bootstrap?.state === FAILED;
  const partial = data?.archive?.lastRun?.status === "partial";
  const unfinished = data?.archive?.lastRun?.status === "running";
  const p = data?.progress;
  return (
    <>
      {unfinished && !data?.indexing && (
        <div
          role="status"
          className="mb-6 rounded-md border border-warn/50 bg-warn/10 px-4 py-2 text-sm text-ink-dim"
        >
          An index pass is running or was interrupted. History may be
          incomplete. If no indexing process is active, run{" "}
          <code>ccpeek ingest</code> to retry.
        </div>
      )}
      {partial && (
        <div className="mb-6 rounded-md border border-warn/50 bg-warn/10 px-4 py-2 text-sm text-ink-dim">
          Some sources could not be indexed. History may be incomplete. Run{" "}
          <code>ccpeek ingest</code> to see the errors and retry.
        </div>
      )}
      {indexFailed && (
        <div className="mb-6 flex items-baseline gap-3 rounded-md border border-red-500/50 bg-surface-1 px-4 py-2 text-sm text-ink-dim">
          <span className="inline-block h-1.5 w-1.5 shrink-0 self-center rounded-full bg-red-500" />
          <span>
            {data?.initializing
              ? "Archive initialization failed. Check the terminal and restart ccpeek to retry."
              : "Indexing failed. Showing what was indexed before the error. Restart ccpeek to retry the pass."}
          </span>
          {data?.bootstrap?.error && (
            <span
              className="ml-auto max-w-96 shrink-0 truncate font-mono text-xs text-ink-faint"
              title={data.bootstrap.error}
            >
              {data.bootstrap.error}
            </span>
          )}
        </div>
      )}
      {importFailed && (
        <div className="mb-6 flex items-baseline gap-3 rounded-md border border-red-500/50 bg-surface-1 px-4 py-2 text-sm text-ink-dim">
          <span className="inline-block h-1.5 w-1.5 shrink-0 self-center rounded-full bg-red-500" />
          <span>
            Importing your v1 database failed — its data is not in this index
            yet. Run <code className="font-mono text-ink">ccpeek migrate</code>{" "}
            to retry and see the error.
          </span>
          {data?.v1Import?.error && (
            <span
              className="ml-auto max-w-96 shrink-0 truncate font-mono text-xs text-ink-faint"
              title={data.v1Import.error}
            >
              {data.v1Import.error}
            </span>
          )}
        </div>
      )}
      {data?.indexing && !indexFailed && (
        <div className="mb-6 flex items-baseline gap-3 rounded-md border border-warn/50 bg-warn/10 px-4 py-2 text-sm text-ink-dim">
          <span className="inline-block h-1.5 w-1.5 shrink-0 animate-pulse self-center rounded-full bg-warn" />
          <span>
            {data?.initializing
              ? "Opening your archive. Waiting for database initialization or maintenance to finish."
              : "Indexing your agent history. Pages fill in live as data lands."}
          </span>
          {p && p.seen > 0 && (
            <span className="ml-auto shrink-0 font-mono text-xs text-ink-faint tabular-nums">
              {p.agent} · {p.seen.toLocaleString()} sources checked ·{" "}
              {p.changed.toLocaleString()} indexed
            </span>
          )}
        </div>
      )}
      {!data && isError && (
        <div
          role="alert"
          className="mb-6 rounded-md border border-warn/50 p-4 text-sm"
        >
          Unable to read archive status. Retrying automatically.{" "}
          <button
            type="button"
            className="text-accent underline"
            onClick={() => void refetch()}
          >
            Retry now
          </button>
        </div>
      )}
      {!data
        ? !isError && <div role="status">Connecting to archive…</div>
        : !data.initializing && children}
    </>
  );
}

// ThemeToggle cycles system → light → dark. The preference persists in
// localStorage and applies before hydration (index.html), so it holds
// across restarts without a flash.
const THEME_ORDER: ThemePref[] = ["system", "light", "dark"];
const THEME_GLYPH: Record<ThemePref, string> = {
  system: "◐",
  light: "☀",
  dark: "☾",
};

function ThemeToggle({ compact = false }: { compact?: boolean }) {
  // Shared state, not a copy per instance — see useThemePref.
  const [pref, setPref] = useThemePref();
  const next = THEME_ORDER[(THEME_ORDER.indexOf(pref) + 1) % 3];
  const label = `Theme: ${pref} — click for ${next}`;
  // Compact drops the text and leans on the glyph; the accessible name
  // stays the full label.
  return (
    <button
      onClick={() => setPref(next)}
      className="microlabel flex items-center gap-2 transition-colors hover:text-ink"
      title={label}
      aria-label={label}
    >
      <span aria-hidden className="text-sm leading-none xl:text-lg">
        {THEME_GLYPH[pref]}
      </span>
      {!compact && <span className="xl:hidden">theme · {pref}</span>}
    </button>
  );
}

// The collapsed rail's short forms, keyed by NAV label. Two characters
// where one is ambiguous: Sessions/Scan and Commands/Compare share
// initials. Each link keeps its full label as title and aria-label, so
// only the visible text shrinks.
const NAV_ABBR: Record<string, string> = {
  Overview: "O",
  Sessions: "Se",
  Live: "L",
  Projects: "Pr",
  Find: "F",
  Usage: "U",
  Insights: "In",
  Commands: "Co",
  Artifacts: "A",
  Scan: "Sc",
  Compare: "Cp",
};

function NavLinks({
  onNavigate,
  collapsed = false,
}: {
  onNavigate?: () => void;
  collapsed?: boolean;
}) {
  return (
    <>
      {NAV.map((n) => (
        <Link
          key={n.to}
          to={n.to}
          onClick={onNavigate}
          title={collapsed ? n.label : undefined}
          aria-label={collapsed ? n.label : undefined}
          activeProps={{
            className:
              "border-l-2 border-accent bg-surface-2/70 text-ink xl:bg-transparent xl:text-accent",
          }}
          inactiveProps={{
            className:
              "border-l-2 border-transparent text-ink-dim hover:bg-surface-2/40 hover:text-ink",
          }}
          activeOptions={{ exact: n.exact ?? false }}
          className={`rounded-r py-1.5 font-sans text-data transition-colors xl:flex xl:items-center xl:rounded-none xl:border-b-2 xl:border-l-0 xl:px-2 xl:text-sm ${
            collapsed ? "px-0 text-center" : "px-3"
          }`}
        >
          {collapsed ? (NAV_ABBR[n.label] ?? n.label.slice(0, 2)) : n.label}
        </Link>
      ))}
    </>
  );
}

// The sidebar's collapsed state persists in localStorage — read
// synchronously in the useState initializer (the getThemePref pattern) so
// the first paint is already the remembered width, and guarded because
// storage access can throw (blocked third-party storage, private modes).
const SIDEBAR_KEY = "ccpeek-sidebar";

function getSidebarCollapsed(): boolean {
  try {
    return localStorage.getItem(SIDEBAR_KEY) === "collapsed";
  } catch {
    return false;
  }
}

function storeSidebarCollapsed(collapsed: boolean) {
  try {
    if (collapsed) localStorage.setItem(SIDEBAR_KEY, "collapsed");
    else localStorage.removeItem(SIDEBAR_KEY);
  } catch {
    // Unstorable is fine — the toggle still works for the session.
  }
}

// The rail is too narrow for "Ctrl K", so the collapsed hint uses the
// caret notation for Ctrl. Apple platforms keep ⌘K, which already fits.
const RAIL_PALETTE_KEY = isApple ? "⌘K" : "^K";

function SidebarFooter({
  collapsed,
  onToggle,
}: {
  collapsed: boolean;
  onToggle: () => void;
}) {
  return (
    <div
      className={`mt-auto space-y-2 pb-4 xl:mt-0 xl:ml-auto xl:flex xl:flex-row xl:items-center xl:gap-2 xl:space-y-0 xl:pb-0 ${
        collapsed ? "flex flex-col items-center px-1" : "px-4"
      }`}
    >
      <ThemeToggle compact={collapsed} />
      {collapsed ? (
        <span
          className="inline-block h-1.5 w-1.5 rounded-full bg-ok"
          title="local · 127.0.0.1"
        />
      ) : (
        <div className="microlabel flex items-center gap-2 xl:hidden min-[1640px]:flex">
          <span className="inline-block h-1.5 w-1.5 rounded-full bg-ok" />
          local · 127.0.0.1
        </div>
      )}
      {/* A real button: the hint used to be an inert <kbd> that looked
          exactly like a control, so clicking it did nothing. */}
      <button
        type="button"
        onClick={() => openPalette()}
        aria-label="Search"
        className="inline-flex items-center gap-3 rounded-control border border-edge px-2 py-1 font-mono text-xs text-ink-dim transition-colors hover:border-edge-strong hover:text-ink"
      >
        {collapsed ? (
          RAIL_PALETTE_KEY
        ) : (
          <>
            Search <kbd className="text-ink-faint">{PALETTE_KEY}</kbd>
          </>
        )}
      </button>
      <button
        type="button"
        onClick={onToggle}
        aria-expanded={!collapsed}
        title={collapsed ? "Expand sidebar" : "Collapse sidebar"}
        aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
        className="microlabel flex items-center gap-2 transition-colors hover:text-ink"
      >
        <span aria-hidden className="text-xs leading-none xl:px-1 xl:text-base">
          {collapsed ? "»" : "«"}
        </span>
        {!collapsed && <span className="xl:hidden">collapse</span>}
      </button>
    </div>
  );
}

function Wordmark({ compact = false }: { compact?: boolean }) {
  return (
    <span className="inline-flex items-center gap-2 font-sans text-lg font-semibold tracking-tight">
      <svg
        viewBox="0 0 25 24"
        className="h-5 w-5 fill-accent"
        aria-hidden="true"
      >
        <path d="M0 0h10v5H5v14h5v5H0zM15 0h10v24H15v-5h5V5h-5zM10 10h5v5h-5z" />
      </svg>
      {!compact && "ccpeek"}
    </span>
  );
}

function Layout() {
  const [menu, setMenu] = useState(false);
  // The desktop rail collapses to a slim strip of abbreviations, and the
  // choice survives restarts. Below md the disclosure menu takes over and
  // this state simply does not apply.
  const [collapsed, setCollapsed] = useState(getSidebarCollapsed);
  const toggleSidebar = useCallback(() => setCollapsed((v) => !v), []);
  useEffect(() => storeSidebarCollapsed(collapsed), [collapsed]);
  useKeyShortcut("[", toggleSidebar);
  return (
    <div className="flex min-h-screen">
      <aside
        className={`fixed inset-y-0 left-0 hidden flex-col border-r border-edge bg-surface-1 overflow-y-auto md:flex xl:bottom-auto xl:z-20 xl:h-14 xl:w-full xl:flex-row xl:items-center xl:gap-1 xl:border-r-0 xl:border-b xl:bg-surface xl:px-4 ${
          collapsed ? "w-12" : "w-52"
        }`}
      >
        <Link
          to="/"
          aria-label={collapsed ? "ccpeek" : undefined}
          title={collapsed ? "ccpeek" : undefined}
          className={`flex items-center gap-0 pt-5 pb-4 xl:py-0 ${
            collapsed ? "justify-center" : "px-4"
          }`}
        >
          <Wordmark compact={collapsed} />
        </Link>
        <nav
          aria-label="Main"
          className={`flex flex-col gap-0.5 xl:h-full xl:flex-row xl:gap-0 ${collapsed ? "px-1" : "px-2"}`}
        >
          <NavLinks collapsed={collapsed} />
        </nav>
        <SidebarFooter collapsed={collapsed} onToggle={toggleSidebar} />
      </aside>

      <div
        className={`min-w-0 flex-1 xl:pt-14 xl:pl-0 ${collapsed ? "md:pl-12" : "md:pl-52"}`}
      >
        <div className="mx-auto max-w-[1500px] px-5 py-5">
          {/* Below md the rail becomes a real disclosure menu. The old
              fallback wrapped every link inline around the logo, which
              reflowed into three ragged rows and marked nothing active. */}
          <div className="mb-4 md:hidden">
            <div className="flex items-center gap-3">
              <Link to="/" className="flex items-center">
                <Wordmark />
              </Link>
              <button
                type="button"
                onClick={() => openPalette()}
                aria-label="Search"
                className="ml-auto rounded-md border border-edge px-2 py-1.5 font-mono text-xs text-ink-dim"
              >
                search
              </button>
              <button
                type="button"
                onClick={() => setMenu((v) => !v)}
                aria-expanded={menu}
                aria-controls="mobile-nav"
                className="rounded-md border border-edge px-2 py-1.5 font-mono text-xs text-ink-dim"
              >
                {menu ? "close" : "menu"}
              </button>
            </div>
            {menu && (
              <nav
                id="mobile-nav"
                aria-label="Main"
                className="mt-2 flex flex-col gap-0.5 rounded-md border border-edge bg-surface-1 py-1"
              >
                <NavLinks onNavigate={() => setMenu(false)} />
                <div className="mt-1 border-t border-edge pt-2">
                  <div className="px-4">
                    <ThemeToggle />
                  </div>
                </div>
              </nav>
            )}
          </div>
          <ArchiveContent>
            {/* Inside the layout, so a failing route keeps the nav rail
                and the user can move on rather than facing a blank page. */}
            <RouteErrorBoundary>
              <Suspense
                fallback={
                  <Loading label="Loading view…">
                    <SkeletonRows rows={6} />
                  </Loading>
                }
              >
                <Outlet />
              </Suspense>
            </RouteErrorBoundary>
          </ArchiveContent>
        </div>
      </div>
      <Palette />
    </div>
  );
}

// Reset the error boundary whenever the route pathname changes so clicking
// navigation after a route crash recovers instead of staying stuck.
function RouteErrorBoundary({ children }: { children: ReactNode }) {
  const pathname = useLocation({ select: (l) => l.pathname });
  return <ErrorBoundary key={pathname}>{children}</ErrorBoundary>;
}

// pickStrings keeps the non-empty string parameters a route understands
// and drops everything else, so URLs stay clean and an unknown or blank
// value can never reach a query. Each route spelled this out per key —
// eleven near-identical `if (typeof s.x === "string" && s.x !== "")` lines
// whose only interesting property was that none of them differed.
function pickStrings<K extends string>(
  s: Record<string, unknown>,
  keys: readonly K[],
): Partial<Record<K, string>> {
  const out: Partial<Record<K, string>> = {};
  for (const k of keys) {
    const v = s[k];
    if (typeof v === "string" && v !== "") out[k] = v;
  }
  return out;
}

// SearchDoorway opens the palette (carrying any ?q) and steps aside to
// the overview, so the URL never rests on a route with nothing to render.
function SearchDoorway() {
  const search = useSearch({ from: "/search" });
  const navigate = useNavigate();
  useEffect(() => {
    // Deferred by a tick: effects run children-first, and this route is a
    // child of the layout that renders the palette — so a synchronous
    // dispatch fires before the palette has registered its listener and
    // is simply lost.
    // Both deferred by a tick, in this order. Effects run children-first
    // and this route is a child of the layout that renders the palette, so
    // a synchronous dispatch fires before the palette has registered its
    // listener. Navigating first would be worse still: it unmounts this
    // component, and the cleanup would cancel the very dispatch it is
    // waiting on.
    const t = window.setTimeout(() => {
      openPalette(search.q ?? "");
      void navigate({ to: "/", replace: true });
    }, 0);
    return () => window.clearTimeout(t);
  }, [search.q, navigate]);
  return null;
}

const rootRoute = createRootRoute({ component: Layout });

// Session-centric URLs: /sessions/$agent/$sessionId.
const routeTree = rootRoute.addChildren([
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/",
    component: OverviewPage,
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/live",
    component: LivePage,
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/workspaces",
    component: ProjectsPage,
    validateSearch: (s: Record<string, unknown>) => pickStrings(s, ["project"]),
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/find",
    component: FindPage,
    validateSearch: (s: Record<string, unknown>) =>
      pickStrings(s, ["q", "agent", "kind", "project"]),
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/sessions",
    component: SessionsPage,
    // Only non-empty filters serialize, keeping /sessions URLs clean.
    validateSearch: (s: Record<string, unknown>) =>
      pickStrings(s, [
        "agent",
        "q",
        "project",
        "model",
        "since",
        "until",
        "subagents",
      ]),
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/sessions/$agent/$sessionId",
    component: SessionDetailPage,
    validateSearch: (s: Record<string, unknown>) => {
      // "transcript" is the default tab and stays out of the URL.
      const { tab } = pickStrings(s, ["tab"]);
      const out: { tab?: string; seq?: number; call?: number } = {};
      if (
        typeof s.call === "number" &&
        Number.isSafeInteger(s.call) &&
        s.call >= 0
      )
        out.call = s.call;
      if (tab !== undefined && tab !== "transcript") out.tab = tab;
      if (
        typeof s.seq === "number" &&
        Number.isSafeInteger(s.seq) &&
        s.seq >= 0
      )
        out.seq = s.seq;
      return out;
    },
  }),
  // Commands and Usage keep their filters in the URL for the same reason
  // Sessions does: every filtered view is a deep link. They were the two views holding filter state privately, so the
  // one thing you could not do with a narrowed cost table or a filtered
  // command list was send it to somebody — or reach it again with the back
  // button.
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/commands",
    component: CommandsPage,
    validateSearch: (s: Record<string, unknown>) =>
      pickStrings(s, ["agent", "q", "since", "until"]),
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/usage",
    component: UsagePage,
    // "day" is the default grouping and stays out of the URL.
    validateSearch: (s: Record<string, unknown>) =>
      pickStrings(s, ["group", "agent", "model", "since", "until"]),
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/insights",
    component: InsightsPage,
    // The first tab is the default and stays out of the URL.
    validateSearch: (s: Record<string, unknown>) =>
      pickStrings(s, ["tab", "agent", "since", "until"]),
  }),
  // /search has no page of its own any more — searching is the palette,
  // reachable from every view. The ROUTE survives because the v1
  // compatibility layer still 301s `/search/?q=…` here (see
  // navigation.spec.ts), and a bookmark that lands on "nothing here" is a
  // regression even when the feature moved somewhere better.
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/search",
    component: SearchDoorway,
    validateSearch: (s: Record<string, unknown>) => pickStrings(s, ["q"]),
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/artifacts",
    component: ArtifactsPage,
    validateSearch: (s: Record<string, unknown>) =>
      pickStrings(s, ["agent", "kind"]),
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/artifacts/$agent/$kind/$name",
    component: ArtifactDetailPage,
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/scan",
    component: ScanPage,
    validateSearch: (s: Record<string, unknown>) =>
      s.ignored === true ? { ignored: true } : {},
  }),
  createRoute({
    getParentRoute: () => rootRoute,
    path: "/compare",
    component: ComparePage,
    validateSearch: (s: Record<string, unknown>) => {
      const out: { a?: string; b?: string } = {};
      if (typeof s.a === "string" && /^[^|]+\|[^|]+$/.test(s.a)) out.a = s.a;
      if (typeof s.b === "string" && /^[^|]+\|[^|]+$/.test(s.b)) out.b = s.b;
      return out;
    },
  }),
]);

export const router = createRouter({
  routeTree,
  // Coming BACK to a list returns the reader to where they were in it,
  // rather than to the top of a thousand rows they have already scrolled
  // past. The windowed pages restore approximately at first — heights are
  // re-estimated on mount and settle as rows measure — and exactly once the
  // rows are back. It never fights the transcript: the scroll-spy's ?seq
  // writes navigate with resetScroll:false, which this leaves alone.
  scrollRestoration: true,
  // A route that throws during load or render degrades to a message
  // rather than unmounting the app; an unknown path says so instead of
  // rendering nothing.
  defaultErrorComponent: ({ error }) => <ErrorPanel error={error} />,
  defaultNotFoundComponent: () => (
    <div className="rounded-md border border-edge bg-surface-1 p-5 text-sm">
      <h2 className="mb-1 font-semibold">Nothing here.</h2>
      <p className="text-ink-dim">
        That URL does not match any ccpeek view.{" "}
        <Link to="/" className="text-accent hover:underline">
          Back to the overview
        </Link>
        .
      </p>
    </div>
  ),
});

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
