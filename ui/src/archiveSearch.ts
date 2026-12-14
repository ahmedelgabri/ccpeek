import { useQuery } from "@tanstack/react-query";
import { api } from "./api";

export const scopes = [
  ["", "All results"],
  ["message", "Messages"],
  ["command", "Commands"],
  ["file", "Files"],
  ["artifact", "Artifacts"],
] as const;

export function useArchiveSearch(
  q: string,
  agent: string,
  project: string,
  kind: string,
) {
  const query = useQuery({
    queryKey: ["search", "finder", q, agent, project],
    queryFn: ({ signal }) => api.find(q, agent, project, signal),
    enabled: !!q.trim(),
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
    isLoading: query.isLoading,
    isFetching: query.isFetching,
  };
}
