import { useState } from "react";
import { Link, useSearch } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import {
  api,
  fmtCost,
  fmtTokens,
  plural,
  shortPath,
  totalTokens,
  type SessionSummary,
} from "../api";
import { LiveInspector } from "./session/LiveInspector";
import { fmtWhen } from "../time";
import {
  AgentChip,
  EmptyNote,
  inputCls,
  LoadError,
  PageHeader,
  SkeletonRows,
  ActivityStrip,
  useSetFilter,
} from "../ui";
import { SessionRow } from "./Sessions";

const key = (s: SessionSummary) => s.agent + "/" + s.id;

export function LivePage() {
  const [selected, select] = useState("");
  const recent = useQuery({
    queryKey: ["sessions", "monitor"],
    queryFn: () =>
      api.sessions({ activity: "true", limit: "40", subagents: "true" }),
  });
  const rows = recent.data ?? [];
  const pinned = rows.find((s) => key(s) === selected);
  const session = pinned ?? rows[0];
  return (
    <>
      <PageHeader
        title="Live monitor"
        lede={
          <span className="trace-meta">
            Latest indexed activity · includes subagents
          </span>
        }
      >
        <button
          className="trace-link ml-auto"
          onClick={() => select("")}
          aria-pressed={!pinned}
        >
          {pinned ? "Follow newest" : "● Following newest"}
        </button>
      </PageHeader>
      {recent.error ? (
        <LoadError error={recent.error} />
      ) : recent.isLoading ? (
        <SkeletonRows rows={6} />
      ) : !session ? (
        <EmptyNote>No sessions yet.</EmptyNote>
      ) : (
        <div className="trace-split">
          <div className="trace-list">
            {rows.map((s) => (
              <button
                type="button"
                className="trace-row"
                key={key(s)}
                aria-pressed={s === session}
                onClick={() => select(key(s))}
              >
                <div className="mb-2 flex items-center justify-between gap-3">
                  <strong className="truncate">
                    {s.title || "(untitled)"}
                  </strong>
                  <AgentChip agent={s.agent} />
                </div>
                <div className="trace-meta mb-2 truncate">
                  {shortPath(s.cwd)}
                </div>
                <div className="trace-meta flex flex-wrap items-center justify-between gap-2">
                  <ActivityStrip kinds={s.recentTools} />
                  {fmtWhen(s.modifiedAt)}
                </div>
              </button>
            ))}
          </div>
          <LiveInspector session={session} />
        </div>
      )}
    </>
  );
}

export function ProjectsPage() {
  const { project } = useSearch({ from: "/workspaces" });
  const choose = useSetFilter("/workspaces");
  const [query, setQuery] = useState("");
  const workspaces = useQuery({
    queryKey: ["sessions", "workspaces"],
    queryFn: api.projects,
  });
  const projects = (workspaces.data ?? []).filter((p) =>
    p.path.toLowerCase().includes(query.toLowerCase()),
  );
  const active = projects.find((p) => p.path === project) ?? projects[0];
  const path = active?.path ?? "";
  const sessions = useQuery({
    queryKey: ["sessions", "project-browser", path],
    queryFn: () =>
      api.sessions({
        project: path,
        subagents: "true",
        activity: "true",
        limit: "20",
      }),
    enabled: !!path,
  });
  const rows = sessions.data ?? [];
  return (
    <>
      <PageHeader
        title="Projects"
        lede={
          <span className="trace-meta">
            {plural(projects.length, "workspace")}
          </span>
        }
      >
        <input
          type="search"
          aria-label="Filter projects"
          className={inputCls + " ml-auto"}
          placeholder="Filter projects…"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
      </PageHeader>
      {workspaces.error ? (
        <LoadError error={workspaces.error} />
      ) : workspaces.isLoading ? (
        <SkeletonRows rows={4} />
      ) : !active ? (
        <EmptyNote>No matching workspaces.</EmptyNote>
      ) : (
        <div className="trace-split lg:grid-cols-[minmax(14rem,1fr)_minmax(0,3fr)]">
          <div className="trace-list">
            {projects.map((p) => (
              <button
                key={p.path}
                className="trace-row"
                aria-pressed={p === active}
                onClick={() => choose({ project: p.path })}
              >
                <div className="truncate font-semibold" title={p.path}>
                  {shortPath(p.path)}
                </div>
                <div className="trace-meta mt-2 flex justify-between gap-2">
                  {plural(p.sessions, "session")}{" "}
                  <span>{fmtWhen(p.lastActive ?? "")}</span>
                </div>
              </button>
            ))}
          </div>
          <section className="trace-inspector">
            <h2 className="text-lg font-semibold">{shortPath(path)}</h2>
            <div className="trace-meta flex flex-wrap gap-4">
              {active.usage ? (
                <span>
                  {fmtTokens(totalTokens(active.usage.tokens))} tokens ·{" "}
                  {fmtCost(active.usage.costUSD, active.usage.hasUnpriced)}
                </span>
              ) : (
                "No usage recorded"
              )}
              <Link
                className="trace-link ml-auto"
                to="/sessions"
                search={{ project: path, subagents: "show" }}
              >
                All sessions in {shortPath(path)} →
              </Link>
            </div>
            <div className="microlabel">Latest sessions</div>
            {sessions.error ? (
              <LoadError error={sessions.error} />
            ) : sessions.isLoading ? (
              <SkeletonRows rows={4} />
            ) : !rows.length ? (
              <EmptyNote>No sessions.</EmptyNote>
            ) : (
              <ul className="divide-y divide-edge">
                {rows.map((s) => (
                  <SessionRow key={key(s)} s={s} dense={false} />
                ))}
              </ul>
            )}
          </section>
        </div>
      )}
    </>
  );
}
