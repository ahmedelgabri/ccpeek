import { useRef, useState } from "react";
import { Link, useSearch } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { api, type SearchHit } from "../api";
import {
  matchCount,
  scopes,
  searchPlaceholder,
  useArchiveSearch,
} from "../archiveSearch";
import { ToolExpansion } from "./session/ToolExpansion";
import { callTarget } from "../nav";
import { stripMarkers } from "../snippet";
import {
  AgentIcon,
  Inspector,
  InspectorRow,
  EmptyNote,
  FilterBar,
  kindLabel,
  LoadError,
  MatchSnippet,
  PageHeader,
  PageSplit,
  SkeletonRows,
  useSetFilter,
  useSlashFocus,
  useUrlText,
} from "../ui";

function hitKey(h: SearchHit) {
  return JSON.stringify([
    h.docType,
    h.agent,
    h.sessionId,
    h.artifact,
    h.seq,
    h.toolSeq,
  ]);
}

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
  const [selected, select] = useState<string>();
  const results = useArchiveSearch(
    input,
    agent,
    path,
    kind,
    input !== q || path !== project,
  );
  const { counts, total, count, hits } = results;
  const active = hits.find((h) => hitKey(h) === selected) ?? hits[0];
  return (
    <>
      <PageHeader title="Search archive">
        <FilterBar
          agent={agent}
          onAgent={(value) => {
            select(undefined);
            set({ agent: value });
          }}
          project={path}
          onProject={(value) => {
            select(undefined);
            setPath(value);
          }}
        />
      </PageHeader>
      <input
        type="search"
        ref={box}
        aria-label="Search archive"
        placeholder={searchPlaceholder(kind)}
        value={input}
        onChange={(e) => {
          select(undefined);
          update(e.target.value);
        }}
        className="trace-input mb-3 w-full px-4 py-3 font-mono text-base"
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
                select(undefined);
                set({ kind: k });
              }}
            >
              {label}
              {!!input.trim() && !results.isLoading && !results.error && (
                <span className="ml-1 font-mono text-meta text-ink-faint">
                  {" "}
                  {k ? counts[k] : total}
                </span>
              )}
            </button>
          ))}
          {input.trim() && !results.error && (
            <span className="trace-meta ml-auto lg:mx-3">
              {results.isLoading
                ? "Searching…"
                : matchCount(hits.length, count)}
            </span>
          )}
        </div>
        {!input.trim() ? (
          <EmptyNote>Type a phrase to search the local archive.</EmptyNote>
        ) : results.error ? (
          <LoadError error={results.error} />
        ) : results.isLoading ? (
          <SkeletonRows rows={5} />
        ) : !active ? (
          <EmptyNote>No matches in this scope.</EmptyNote>
        ) : (
          <PageSplit
            list={hits.map((h) => (
              <InspectorRow
                key={hitKey(h)}
                selected={h === active}
                onSelect={() => select(hitKey(h))}
                meta={
                  <>
                    {kindLabel(h.docType)} · <AgentIcon agent={h.agent} />
                  </>
                }
              >
                <span className="mt-1 block truncate">
                  {h.toolSeq != null
                    ? stripMarkers(h.snippet)
                    : h.title || h.artifact || stripMarkers(h.snippet)}
                </span>
              </InspectorRow>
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
    <Inspector
      label="Match preview"
      meta={
        <>
          <AgentIcon agent={h.agent} />
          <span className="microlabel">
            {kindLabel(h.docType)} · Match {index} / {count}
          </span>
        </>
      }
      title={h.title || h.artifact || h.sessionId}
    >
      <MatchSnippet text={h.snippet} />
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
          {...callTarget(h.agent, h.sessionId, h.toolSeq)}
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
    </Inspector>
  );
}
