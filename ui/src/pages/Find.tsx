import { useRef, useState } from "react";
import { Link, useSearch } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { api, type SearchHit } from "../api";
import { scopes, useArchiveSearch } from "../archiveSearch";
import { ToolExpansion } from "./session/ToolExpansion";
import { markSnippet, stripMarkers } from "../snippet";
import {
  AgentChip,
  EmptyNote,
  FilterBar,
  inputCls,
  kindLabel,
  LoadError,
  PageHeader,
  PageSplit,
  SkeletonRows,
  useSetFilter,
  useSlashFocus,
  useUrlText,
} from "../ui";

export function FindPage() {
  const {
    q = "",
    kind = "",
    agent = "",
    project = "",
  } = useSearch({ from: "/find" });
  const set = useSetFilter("/find");
  const [input, update] = useUrlText(q, (value) => set({ q: value }));
  const [path, setPath] = useUrlText(project, (value) =>
    set({ project: value }),
  );
  const box = useRef<HTMLInputElement>(null);
  useSlashFocus(box);
  const [index, select] = useState(0);
  const results = useArchiveSearch(q, agent, project, kind);
  const { counts, total, count, hits } = results;
  const active = hits[Math.min(index, hits.length - 1)];
  return (
    <>
      <PageHeader title="Search archive">
        <FilterBar
          agent={agent}
          onAgent={(value) => {
            select(0);
            set({ agent: value });
          }}
        >
          <input
            type="search"
            aria-label="Project path"
            className={inputCls}
            placeholder="Project path…"
            value={path}
            onChange={(e) => {
              select(0);
              setPath(e.target.value);
            }}
          />
        </FilterBar>
      </PageHeader>
      <input
        type="search"
        ref={box}
        aria-label="Search archive"
        placeholder={
          kind === "command" || kind === "file"
            ? "Match literal text…"
            : "Search messages, commands, paths and artifacts…"
        }
        value={input}
        onChange={(e) => {
          select(0);
          update(e.target.value);
        }}
        className="mb-3 w-full rounded-card border border-edge bg-surface-1 px-4 py-3 font-mono"
      />
      <div className="grid gap-3 lg:grid-cols-[11rem_minmax(0,1fr)]">
        <div className="flex flex-wrap gap-2 lg:flex-col lg:items-stretch">
          <div className="hidden lg:block microlabel p-2">Search in</div>
          {scopes.map(([k, label]) => (
            <button
              key={k}
              className="rounded border border-edge px-3 py-1 text-sm aria-pressed:border-accent aria-pressed:text-accent lg:flex lg:justify-between lg:py-2.5 lg:aria-pressed:bg-accent/10"
              aria-pressed={kind === k}
              onClick={() => {
                select(0);
                set({ kind: k });
              }}
            >
              {label}
              {!!q.trim() && !results.isLoading && !results.error && (
                <span className="ml-1 font-mono text-meta text-ink-faint">
                  {" "}
                  {k ? counts[k] : total}
                </span>
              )}
            </button>
          ))}
          <span className="trace-meta ml-auto lg:mx-3">
            {hits.length < count ? `${hits.length} of ${count}` : hits.length}{" "}
            matches
          </span>
        </div>
        {!q.trim() ? (
          <EmptyNote>Type a phrase to search the local archive.</EmptyNote>
        ) : results.error ? (
          <LoadError error={results.error} />
        ) : results.isLoading ? (
          <SkeletonRows rows={5} />
        ) : !active ? (
          <EmptyNote>No matches in this scope.</EmptyNote>
        ) : (
          <PageSplit
            list={hits.map((h, i) => (
              <button
                key={i}
                className="trace-row"
                aria-pressed={h === active}
                onClick={() => select(i)}
              >
                <span className="trace-meta">
                  {kindLabel(h.docType)} · {h.agent}
                </span>
                <span className="mt-1 block truncate">
                  {h.toolSeq != null
                    ? stripMarkers(h.snippet)
                    : h.title || h.artifact || stripMarkers(h.snippet)}
                </span>
              </button>
            ))}
          >
            <MatchPreview
              hit={active}
              index={hits.indexOf(active) + 1}
              count={hits.length}
            />
          </PageSplit>
        )}
      </div>
    </>
  );
}

function MatchPreview({
  hit: h,
  index,
  count,
}: {
  hit: SearchHit;
  index: number;
  count: number;
}) {
  const seq = h.seq ?? 0;
  const source = useQuery({
    queryKey: ["session", h.agent, h.sessionId, "match", seq],
    queryFn: () =>
      api.transcript(h.agent, h.sessionId ?? "", {
        fromSeq: String(Math.max(0, seq - 12)),
        limit: String(Math.min(13, seq + 1)),
      }),
    enabled: !!h.sessionId,
  });
  const message = source.data?.find((m) => m.seq === seq);
  const prompt = source.data?.findLast(
    (m) => m.seq < seq && m.kind === "message" && m.role === "user" && m.text,
  );
  return (
    <section aria-label="Match preview" className="trace-inspector">
      <div className="flex items-center justify-between">
        <AgentChip agent={h.agent} />
        <span className="microlabel">
          {kindLabel(h.docType)} · Match {index} / {count}
        </span>
      </div>
      <h2 className="text-xl font-semibold">
        {h.title || h.artifact || h.sessionId}
      </h2>
      <p
        className="whitespace-pre-wrap border-l-2 border-accent pl-4 font-mono text-data [&_mark]:bg-tool-shell/25 [&_mark]:text-tool-shell"
        dangerouslySetInnerHTML={{ __html: markSnippet(h.snippet) }}
      />
      {source.error ? (
        <LoadError error={source.error} />
      ) : (
        message?.seq === seq &&
        message.text && (
          <p className="line-clamp-6 whitespace-pre-wrap text-sm text-ink-dim">
            {message.text}
          </p>
        )
      )}
      {prompt && (
        <aside className="border-t border-edge pt-3">
          <h3 className="microlabel">Previous prompt</h3>
          <p className="line-clamp-3 text-sm text-assistant">{prompt.text}</p>
        </aside>
      )}
      {h.sessionId && h.toolSeq != null && (
        <Link
          className="trace-link"
          to="/sessions/$agent/$sessionId"
          params={{ agent: h.agent, sessionId: h.sessionId }}
          search={{ tab: "trace", call: h.toolSeq }}
        >
          Open in Trace
        </Link>
      )}
      {h.sessionId && h.toolSeq != null && (
        <div aria-label="Recorded call" className="min-w-0">
          <ToolExpansion
            key={h.toolSeq}
            agent={h.agent}
            sessionId={h.sessionId}
            seq={h.toolSeq}
            showResult
          />
        </div>
      )}
      {h.sessionId ? (
        <Link
          className="trace-link"
          to="/sessions/$agent/$sessionId"
          params={{ agent: h.agent, sessionId: h.sessionId }}
          search={{ seq }}
        >
          Open source
        </Link>
      ) : (
        h.artifact && (
          <Link
            className="trace-link"
            to="/artifacts/$agent/$kind/$name"
            params={{ kind: h.docType, agent: h.agent, name: h.artifact }}
          >
            Open source
          </Link>
        )
      )}
    </section>
  );
}
