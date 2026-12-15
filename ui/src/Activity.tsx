import { useEffect, useReducer, type ReactNode } from "react";
import { plural, type api, type SessionSummary } from "./api";
import { pinWhenFits } from "./ui";

const pinActivity = pinWhenFits(0.5);
const ACTIVITY_HINT = "Session updated in the last 2 minutes";
const ACTIVE_MS = 2 * 60 * 1000;
export type Projects = Awaited<ReturnType<typeof api.projects>>;

export function ActivityDot() {
  return (
    <span
      role="img"
      aria-label={ACTIVITY_HINT}
      title={ACTIVITY_HINT}
      className="inline-block size-2 shrink-0 self-center rounded-full bg-accent animate-pulse"
    />
  );
}

export function useActivity(
  sessions: SessionSummary[],
  projects: Projects = [],
) {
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
  return { recent, history, activeProjects };
}

export function ActiveSessions({
  count,
  pin = false,
  children,
}: {
  count: number;
  pin?: boolean;
  children: ReactNode;
}) {
  return (
    <section className="active-sessions" ref={pin ? pinActivity : undefined}>
      <h2
        className="flex items-center gap-2 border-b border-accent/25 bg-accent/10 px-3 py-2 text-sm font-semibold text-accent sm:px-4"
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
        Active now
        <span className="rounded-full bg-accent/15 px-2 py-0.5 font-mono text-micro font-medium tabular-nums">
          <span className="sm:hidden" aria-hidden>
            {count}
          </span>
          <span className="max-sm:sr-only">{plural(count, "session")}</span>
        </span>
        <span className="ml-auto font-mono text-micro font-normal text-ink-dim">
          Last 2 min
        </span>
      </h2>
      {children}
    </section>
  );
}
