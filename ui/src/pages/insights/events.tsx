import { Link } from "@tanstack/react-router";
import type { EventRow } from "../../api";
import { fmtDuration, fmtWhen, fullWhen } from "../../time";
import { AgentIcon, EmptyNote } from "../../ui";

// EVENT_LABEL names each event kind for reading; the stored slug is what
// filters and URLs carry.
const EVENT_LABEL: Record<string, string> = {
  api_error: "API error",
  aborted: "aborted",
  tool_denied: "tool refused",
  pr_link: "pull request",
  turn: "turn",
  compaction: "compaction",
  hook: "hook",
};

// PullRequest is one PR with every session that linked it.
interface PullRequest {
  url: string;
  repository: string;
  number?: number;
  last: string;
  sessions: EventRow[];
}

// groupPRs folds pr_link events (newest first) into one row per PR URL,
// keeping each session once.
export function groupPRs(events: EventRow[]): PullRequest[] {
  const byURL = new Map<string, PullRequest>();
  for (const e of events) {
    const url = e.detail ?? "";
    if (!url) continue;
    let pr = byURL.get(url);
    if (!pr) {
      const n = e.payload?.number;
      pr = {
        url,
        repository: e.label ?? "",
        number: typeof n === "number" ? n : undefined,
        last: e.at ?? "",
        sessions: [],
      };
      byURL.set(url, pr);
    }
    if (!pr.sessions.some((s) => s.sessionId === e.sessionId)) {
      pr.sessions.push(e);
    }
  }
  return [...byURL.values()];
}

// PRLink opens a pull request on its host. The URL comes from an agent
// transcript, so only http(s) links render as links at all.
export function PRLink({ pr }: { pr: PullRequest }) {
  const label = `${pr.repository}${pr.number ? `#${pr.number}` : ""}`;
  if (!/^https?:\/\//.test(pr.url)) return <span>{label}</span>;
  return (
    <a
      href={pr.url}
      target="_blank"
      rel="noreferrer noopener"
      className="font-mono text-accent hover:underline"
    >
      {label}
    </a>
  );
}

// EventList shows session events newest first, each linking to the
// transcript entry it arrived with. The Insights page lists them across
// sessions (showSession); a session's own Events tab drops the session
// column and jumps within the page instead.
export function EventList({
  events,
  compact = false,
  showSession = true,
  onJump,
  empty = "No events in this range.",
}: {
  events: EventRow[];
  compact?: boolean;
  showSession?: boolean;
  onJump?: (seq: number) => void;
  empty?: string;
}) {
  if (events.length === 0) return <EmptyNote>{empty}</EmptyNote>;
  return (
    <ul className="divide-y divide-edge">
      {events.map((e, i) =>
        compact ? (
          <li key={i}>
            <Link
              className="block py-3 hover:text-accent"
              title={e.detail}
              to="/sessions/$agent/$sessionId"
              params={{ agent: e.agent, sessionId: e.sessionId }}
              search={{ seq: e.messageSeq }}
            >
              <span className="flex items-baseline gap-2">
                <strong className="truncate text-sm font-semibold">
                  {e.sessionTitle || e.sessionId}
                </strong>
                <span
                  className="trace-meta ml-auto shrink-0"
                  title={fullWhen(e.at ?? "")}
                >
                  {fmtWhen(e.at ?? "").slice(0, 10)}
                </span>
              </span>
              <span className="trace-meta block truncate">
                {[
                  e.cwd?.split("/").at(-1),
                  e.agent,
                  fmtWhen(e.at ?? "").slice(11),
                  e.label || e.kind,
                  e.status,
                ]
                  .filter(Boolean)
                  .join(" · ")}
              </span>
            </Link>
          </li>
        ) : (
          <li
            key={`${e.agent}/${e.sessionId}/${e.messageSeq}/${e.kind}/${i}`}
            className="flex min-w-0 flex-wrap items-baseline gap-x-3 gap-y-1 px-3 py-2 text-sm"
          >
            <span
              title={fullWhen(e.at ?? "")}
              className="w-32 shrink-0 font-mono text-meta text-ink-faint tabular-nums"
            >
              {fmtWhen(e.at ?? "")}
            </span>
            {showSession && <AgentIcon agent={e.agent} />}
            <span className="shrink-0 rounded bg-surface-2 px-1.5 py-0.5 font-mono text-micro text-accent">
              {EVENT_LABEL[e.kind] ?? e.kind}
            </span>
            {e.durationMs !== undefined && (
              <span className="shrink-0 font-mono text-meta text-ink tabular-nums">
                {fmtDuration(e.durationMs)}
              </span>
            )}
            {(e.label || e.status) && (
              <span className="min-w-0 truncate font-mono text-meta text-ink-dim">
                {[e.label, e.status].filter(Boolean).join(" · ")}
              </span>
            )}
            <span
              title={e.detail}
              className="min-w-0 flex-1 truncate text-meta text-ink-dim"
            >
              {e.detail}
            </span>
            {showSession ? (
              <Link
                to="/sessions/$agent/$sessionId"
                params={{ agent: e.agent, sessionId: e.sessionId }}
                search={{ seq: e.messageSeq }}
                title={e.sessionTitle}
                className="min-w-0 max-w-64 truncate text-meta text-accent hover:underline"
              >
                {e.sessionTitle || e.sessionId.slice(0, 8)} ↗#{e.messageSeq}
              </Link>
            ) : (
              onJump && (
                <button
                  type="button"
                  onClick={() => onJump(e.messageSeq)}
                  title={`Jump to message #${e.messageSeq} in the transcript`}
                  className="shrink-0 font-mono text-micro text-ink-faint tabular-nums hover:text-accent"
                >
                  ↗ #{e.messageSeq}
                </button>
              )
            )}
          </li>
        ),
      )}
    </ul>
  );
}
