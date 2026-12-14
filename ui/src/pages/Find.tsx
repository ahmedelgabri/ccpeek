import { useRef, useState } from "react";
import { Link, useSearch } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { api, type SearchHit } from "../api";
import { markSnippet, stripMarkers } from "../snippet";
import {
  AgentChip,
  EmptyNote,
  FilterBar,
  inputCls,
  kindLabel,
  LoadError,
  PageHeader,
  SkeletonRows,
  useSetFilter,
  useSlashFocus,
  useUrlText,
} from "../ui";

const scopes = [
  ["", "Text"],
  ["message", "Messages"],
  ["command", "Commands"],
  ["file", "Files"],
  ["artifact", "Artifacts"],
] as const;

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
  const results = useQuery({
    queryKey: ["search", "finder", q, agent, kind, project],
    queryFn: () => api.search(q, agent, "100", kind, project),
    enabled: !!q.trim(),
  });
  const hits = results.data ?? [];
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
            : "Search messages and artifacts…"
        }
        value={input}
        onChange={(e) => {
          select(0);
          update(e.target.value);
        }}
        className="mb-3 w-full rounded-card border border-edge bg-surface-1 px-4 py-3 font-mono"
      />
      <div className="mb-4 flex flex-wrap items-center gap-2">
        {scopes.map(([k, label]) => (
          <button
            key={k}
            className="rounded border border-edge px-3 py-1 text-sm aria-pressed:border-accent aria-pressed:text-accent"
            aria-pressed={kind === k}
            onClick={() => {
              select(0);
              set({ kind: k });
            }}
          >
            {label}
          </button>
        ))}
        <span className="trace-meta ml-auto">
          {hits.length === 100 ? "First 100" : hits.length} matches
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
        <div className="trace-split">
          <div className="trace-list">
            {hits.map((h, i) => (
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
                  {h.title || h.artifact || stripMarkers(h.snippet)}
                </span>
              </button>
            ))}
          </div>
          <MatchPreview hit={active} />
        </div>
      )}
    </>
  );
}

function MatchPreview({ hit: h }: { hit: SearchHit }) {
  const seq = h.seq ?? 0;
  const source = useQuery({
    queryKey: ["session", h.agent, h.sessionId, "match", seq],
    queryFn: () =>
      api.transcript(h.agent, h.sessionId ?? "", {
        fromSeq: String(seq),
        limit: "1",
      }),
    enabled: !!h.sessionId,
  });
  const message = source.data?.[0];
  return (
    <section aria-label="Match preview" className="trace-inspector">
      <div className="flex items-center justify-between">
        <AgentChip agent={h.agent} />
        <span className="microlabel">{kindLabel(h.docType)}</span>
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
