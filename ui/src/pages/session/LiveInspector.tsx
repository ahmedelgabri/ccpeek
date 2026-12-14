import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import {
  api,
  fmtCost,
  fmtTokens,
  plural,
  totalTokens,
  type SessionSummary,
} from "../../api";
import { sessionKey } from "../../live";
import { fmtWhen, localClock } from "../../time";
import { EmptyNote, LoadError, SkeletonRows, toolColor } from "../../ui";

export function LiveInspector({ session: s }: { session: SessionSummary }) {
  const params = { agent: s.agent, sessionId: s.id };
  const offset = Math.max(0, s.toolCalls - 5);
  const message = useQuery({
    queryKey: [...sessionKey(s.agent, s.id), "latest-message", s.messages],
    queryFn: () =>
      api.transcript(s.agent, s.id, {
        fromSeq: String(Math.max(0, s.messages - 1)),
        limit: "1",
      }),
    enabled: s.messages > 0,
  });
  const latest = message.data?.[0];
  const recent = useQuery({
    queryKey: [...sessionKey(s.agent, s.id), "recent-tools", offset],
    queryFn: () => api.sessionTools(s.agent, s.id, { offset, limit: 5 }),
  });
  const [limit, setLimit] = useState(5);
  const calls = recent.data ?? [];
  return (
    <section className="trace-inspector" aria-label="Recent activity">
      <div className="microlabel flex justify-between">
        {s.agent}
        <span>Updated {fmtWhen(s.modifiedAt)}</span>
      </div>
      <h2 className="text-xl font-semibold">{s.title || "(untitled)"}</h2>
      <div className="trace-meta">
        {plural(s.messages, "message")} · {plural(s.toolCalls, "tool call")} ·{" "}
        {fmtTokens(totalTokens(s.tokens))} tokens ·{" "}
        {fmtCost(s.costUSD, !!s.unpricedTokens)}
      </div>
      {message.error ? (
        <LoadError error={message.error} />
      ) : (
        latest && (
          <Link
            className="block rounded border border-edge bg-surface p-3 hover:border-accent"
            to="/sessions/$agent/$sessionId"
            params={params}
            search={{ seq: latest.seq }}
          >
            <span className="microlabel">
              Latest message · {latest.role} · #{latest.seq}
            </span>
            <span className="mt-2 line-clamp-4 whitespace-pre-wrap text-sm">
              {latest.text || latest.kind}
            </span>
          </Link>
        )
      )}
      <div className="flex flex-wrap items-center justify-between">
        <h3 className="microlabel">Latest calls</h3>
        {calls.length > 1 && (
          <button
            className="trace-link"
            onClick={() => setLimit(limit === 5 ? 1 : 5)}
          >
            {limit === 5 ? "Latest only" : "Show recent"}
          </button>
        )}
      </div>
      {recent.error ? (
        <LoadError error={recent.error} />
      ) : recent.isLoading ? (
        <SkeletonRows rows={4} />
      ) : !calls.length ? (
        <EmptyNote>No tool calls recorded.</EmptyNote>
      ) : (
        calls
          .slice(-limit)
          .toReversed()
          .map((t) => (
            <Link
              className="block border-t border-edge pt-3"
              key={t.seq}
              to="/sessions/$agent/$sessionId"
              params={params}
              search={{ tab: "trace", call: t.seq }}
            >
              <div className="trace-meta flex gap-3">
                <span style={{ color: toolColor(t.kind) }}>{t.name}</span>
                {localClock(t.at ?? "")}{" "}
                <span className="ml-auto">{t.status}</span>
              </div>
              <pre className="mt-1 line-clamp-3 whitespace-pre-wrap font-mono text-data">
                {t.detail}
              </pre>
            </Link>
          ))
      )}
      <div className="flex flex-wrap gap-5">
        <Link
          className="trace-link"
          to="/sessions/$agent/$sessionId"
          params={params}
        >
          Open transcript
        </Link>
        {(s.subagentCount ?? 0) > 0 && (
          <Link
            className="trace-link"
            to="/sessions/$agent/$sessionId"
            params={params}
            search={{ tab: "subagents" }}
          >
            Child branches →
          </Link>
        )}
        <Link
          className="trace-link"
          to="/sessions/$agent/$sessionId"
          params={params}
          search={{ tab: "trace" }}
        >
          Trace →
        </Link>
        <Link
          className="trace-link"
          to="/sessions/$agent/$sessionId"
          params={params}
          search={{ tab: "replay" }}
        >
          Replay →
        </Link>
      </div>
    </section>
  );
}
