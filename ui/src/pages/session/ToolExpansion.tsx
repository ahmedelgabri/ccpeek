import { lazy, Suspense, useRef, type ReactNode } from "react";
import { LoadError } from "../../ui";
import { useQuery } from "@tanstack/react-query";
import { useHighlight } from "../../highlight";
import { api } from "../../api";
import { sessionKey } from "../../live";
import { formatScript } from "../../formatScript";

// Lazy so @pierre/diffs ships as its own chunk, loaded on the first
// opened file change.
const DiffView = lazy(() =>
  import("../../Diff").then((m) => ({ default: m.DiffView })),
);

// Kinds whose detail is source code rather than a path.
const CODE_LANGUAGE: Record<string, string> = {
  shell: "language-bash",
  script: "language-javascript",
};

export function isCodeKind(kind: string): boolean {
  return Object.hasOwn(CODE_LANGUAGE, kind);
}

// ToolExpansion mounts only when a chip or row is opened: opening is
// what fetches the full payload — the 16 KiB diff excerpts never ride
// list responses.
export function ToolExpansion({
  agent,
  sessionId,
  seq,
  showResult = false,
  inlinePath,
  archived,
}: {
  agent: string;
  sessionId: string;
  seq: number;
  showResult?: boolean;
  inlinePath?: string;
  archived?: (excerpt?: string) => ReactNode;
}) {
  const q = useQuery({
    queryKey: [...sessionKey(agent, sessionId), "tooldetail", seq],
    queryFn: () => api.sessionToolDetail(agent, sessionId, seq),
  });
  // The payload highlights ITSELF, keyed on the answer that arrives. Its
  // three hosts — the transcript's chips, the tools grid, the files tab —
  // each ran (or did not run) their own pass over a container, and none of
  // them could have known when this fetch resolved, so a shell command
  // opened in the tools or files tab stayed unstyled.
  const isScript = q.data?.kind === "script";
  const script = useQuery({
    queryKey: [...sessionKey(agent, sessionId), "toolscript", seq],
    queryFn: () => formatScript(q.data?.detail ?? ""),
    enabled: isScript,
    staleTime: Infinity,
  });
  const body = useRef<HTMLDivElement>(null);
  useHighlight(body, [q.data, script.data]);
  // A script renders only once formatted: the highlighter rewrites the
  // block in place, so swapping its text afterwards would fight React.
  if (q.isLoading || (isScript && script.isPending))
    return <p className="font-mono text-meta text-ink-dim">Loading…</p>;
  const d = q.data;
  if (!d) return <LoadError error={q.error ?? "not found"} compact />;
  const diff =
    (d.kind === "file_edit" || d.kind === "file_write") && (d.old || d.new);
  return (
    <div ref={body} className="space-y-3">
      {diff ? (
        <Suspense
          fallback={
            <p className="font-mono text-meta text-ink-dim">Loading…</p>
          }
        >
          <DiffView old={d.old ?? ""} new={d.new ?? ""} path={d.detail} />
        </Suspense>
      ) : inlinePath && d.detail === inlinePath ? (
        !d.resultExcerpt &&
        d.durationMs == null && (
          <p className="trace-meta">No result recorded.</p>
        )
      ) : d.detail ? (
        <pre
          className={`${isScript ? "max-h-[32rem]" : "max-h-64"} trace-excerpt`}
        >
          <code
            className={`block whitespace-pre-wrap ${CODE_LANGUAGE[d.kind] ?? ""}`}
          >
            {isScript ? (script.data ?? d.detail) : d.detail}
          </code>
        </pre>
      ) : (
        <p className="text-sm text-ink-faint">No detail recorded.</p>
      )}
      {showResult && (d.resultExcerpt || d.durationMs != null) && (
        <div>
          <div className="microlabel flex justify-between">
            {d.resultExcerpt && <span>Result excerpt</span>}
            {d.durationMs != null && <span>{d.durationMs} ms</span>}
          </div>
          {d.resultExcerpt && (
            <pre className="mt-1 max-h-56 overflow-auto font-mono text-data wrap-anywhere whitespace-pre-wrap">
              {d.imageResult ? "Image result" : d.resultExcerpt}
            </pre>
          )}
        </div>
      )}
      {archived?.(d.resultExcerpt)}
    </div>
  );
}
// JumpButton links a tool call / file change back to the message that
// issued it: it navigates the transcript to that seq, where the shared
// anchoring loads the window around it and scrolls it into view.
export function JumpButton({
  seq,
  onJump,
}: {
  seq: number;
  onJump: (seq: number) => void;
}) {
  return (
    <button
      onClick={(e) => {
        e.stopPropagation();
        onJump(seq);
      }}
      title={`Jump to message #${seq} in the transcript`}
      className="shrink-0 font-mono text-micro text-ink-faint tabular-nums hover:text-accent"
    >
      ↗ #{seq}
    </button>
  );
}
