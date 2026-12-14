import { useQuery } from "@tanstack/react-query";
import { api, plural } from "./api";

export const scopes = [
  ["", "All results"],
  ["message", "Messages"],
  ["command", "Commands"],
  ["file", "Files"],
  ["artifact", "Artifacts"],
] as const;

export function matchCount(shown: number, total: number) {
  return (
    (shown < total ? `${shown} of ` : "") + plural(total, "match", "matches")
  );
}

export function searchPlaceholder(kind: string) {
  return kind === "command" || kind === "file"
    ? "Match literal text…"
    : "Search messages, commands, paths and artifacts…";
}

export function useArchiveSearch(
  q: string,
  agent: string,
  project: string,
  kind: string,
  settling: boolean,
) {
  // While the text is changing, neither client should offer old hits to open.
  const term = settling ? "" : q.trim();
  const query = useQuery({
    queryKey: ["search", "finder", term, agent, project],
    queryFn: ({ signal }) => api.find(term, agent, project, signal),
    enabled: !!term,
  });
  const counts = query.data?.counts ?? {};
  const total = Object.values(counts).reduce((a, b) => a + b, 0);
  const hits = query.data?.hits ?? [];
  return {
    counts,
    total,
    count: kind ? (counts[kind] ?? 0) : total,
    hits: kind
      ? hits.filter((h) => (h.artifact ? "artifact" : h.docType) === kind)
      : hits,
    error: query.error,
    isLoading: settling || query.isLoading,
    isFetching: settling || query.isFetching,
  };
}
