import type { QueryClient, QueryKey } from "@tanstack/react-query";

// Live updates. The server streams the archive's
// change feed over SSE; each change says WHAT changed, so only the views
// that show it refetch:
//
//   session.tail    one session's transcript changed from from_seq on
//   session.update  anything else about one session changed
//   session.remove  one session is gone
//   aggregates      cross-session data (rollups, usage owners, links)
//   scan            secret findings or their ignore state
//   reset           changes were missed: refetch everything
//   status          this server's state (readiness, indexing progress)
//
// EventSource resumes with Last-Event-ID after a reconnect, so a dropped
// connection loses nothing.

export interface FeedChange {
  id: number;
  at: string;
  kind: string;
  agent?: string;
  session?: string;
  from_seq?: number;
  to_seq?: number;
}

// Every query about ONE session starts with this key, so a change to that
// session invalidates exactly its queries with one prefix match.
export const sessionKey = (agent: string, id: string) =>
  ["session", agent, id] as const;

const isTranscript = (key: QueryKey) =>
  key[0] === "session" && key[3] === "transcript";

// Pure client-side Prettier formatting cache (staleTime: Infinity) does not
// change when new messages or tool results append to a session's tail.
// Tool details (tooldetail) ARE invalidated so expanded in-flight tool calls
// pick up their late tool_result payload in realtime.
const isTailImmutable = (key: QueryKey) =>
  key[0] === "session" && key[3] === "toolscript";

// Broad invalidation touches cross-session lists, aggregates, search, and open
// artifacts (which share the aggregates feed event), leaving open session
// details, health, and client-side formatting caches alone.
const BROAD_ROOTS = new Set<unknown>([
  "stats",
  "sessions",
  "usage",
  "blocks",
  "commands",
  "artifact",
  "artifacts",
  "artifact-kinds",
  "eventStats",
  "toolStats",
  "sessionEvents",
  "changes",
  "effort",
  "compare-sessions",
  "search",
]);

// A session's own views refetch quickly: the reader is watching it.
const SESSION_FLUSH_MS = 250;
// Lists and aggregates refetch at most this often. During a first index
// pass the feed changes several times a second for minutes, and every
// list on screen refetching that often would compete with ingest for the
// database.
const BROAD_FLUSH_MS = 3000;

type TailListener = (change: FeedChange) => void;
const tailListeners = new Set<TailListener>();

// onSessionTail lets the open transcript append new messages itself
// instead of refetching every loaded page. It returns the unsubscribe.
export function onSessionTail(listener: TailListener): () => void {
  tailListeners.add(listener);
  return () => tailListeners.delete(listener);
}

export function startLive(queryClient: QueryClient) {
  // Sessions whose non-transcript views are stale; "agent\0id" keys.
  const sessions = new Set<string>();
  // Transcripts to refetch whole (update/remove/scan), same keys.
  const transcripts = new Set<string>();
  let broad = false;
  let scanChanged = false;
  let everything = false;
  let sessionTimer: number | undefined;
  let broadTimer: number | undefined;
  let lastBroad = 0;

  const invalidate = (predicate: (key: QueryKey) => boolean) =>
    void queryClient.invalidateQueries({
      predicate: (q) => predicate(q.queryKey),
      refetchType: "active",
    });

  const flushSessions = () => {
    sessionTimer = undefined;
    for (const key of sessions) {
      const [agent, id] = key.split("\0");
      const whole = transcripts.has(key);
      invalidate(
        (k) =>
          k[0] === "session" &&
          k[1] === agent &&
          k[2] === id &&
          (whole || (!isTranscript(k) && !isTailImmutable(k))),
      );
    }
    sessions.clear();
    transcripts.clear();
  };

  const flushBroad = () => {
    broadTimer = undefined;
    lastBroad = Date.now();
    // Session views follow their own changes; a broad refresh only touches
    // cross-session lists/aggregates (plus scan when scan findings changed).
    const all = everything;
    const includeScan = scanChanged;
    invalidate(
      (k) =>
        all ||
        BROAD_ROOTS.has(k[0]) ||
        (includeScan && (k[0] === "scan" || k[0] === "scan-rules")),
    );
    broad = false;
    scanChanged = false;
    everything = false;
  };

  const schedule = () => {
    if (sessions.size > 0 && sessionTimer === undefined)
      sessionTimer = window.setTimeout(flushSessions, SESSION_FLUSH_MS);
    if ((broad || scanChanged || everything) && broadTimer === undefined) {
      const wait = Math.max(0, lastBroad + BROAD_FLUSH_MS - Date.now());
      broadTimer = window.setTimeout(flushBroad, wait);
    }
  };

  const apply = (c: FeedChange) => {
    switch (c.kind) {
      case "session.tail":
      case "session.update":
      case "session.remove": {
        if (!c.agent || !c.session) return;
        const key = `${c.agent}\0${c.session}`;
        sessions.add(key);
        if (c.kind === "session.tail") {
          for (const l of tailListeners) l(c);
        } else {
          transcripts.add(key);
        }
        // Lists show titles, costs and counts of the sessions they hold.
        broad = true;
        return;
      }
      case "aggregates":
        broad = true;
        return;
      case "scan":
        broad = true;
        scanChanged = true;
        return;
      case "pricing":
        // New prices change costs everywhere, transcripts included.
        everything = true;
        return;
    }
  };

  // EventSource does not auto-reconnect after an HTTP error status (4xx/5xx,
  // e.g. dev proxy or server restart), which moves readyState to CLOSED.
  // Reconnect with bounded exponential backoff when that happens.
  let reconnectDelay = 1000;
  let reconnectTimer: number | undefined;
  const connect = (isReconnect: boolean) => {
    const events = new EventSource("/api/v1/events");
    events.addEventListener("open", () => {
      reconnectDelay = 1000;
      if (isReconnect) {
        everything = true;
        schedule();
      }
    });
    events.addEventListener("changes", (e: MessageEvent<string>) => {
      // A claim about the server, checked like parseEnvelope (api.ts) does.
      let body: { changes: FeedChange[] };
      try {
        body = JSON.parse(e.data);
      } catch {
        everything = true;
        schedule();
        return;
      }
      if (!Array.isArray(body?.changes)) {
        everything = true;
        schedule();
        return;
      }
      for (const c of body.changes) apply(c);
      schedule();
    });
    events.addEventListener("reset", () => {
      everything = true;
      schedule();
    });
    events.addEventListener("status", () => {
      void queryClient.invalidateQueries({ queryKey: ["health"] });
    });
    events.addEventListener("error", () => {
      if (events.readyState !== EventSource.CLOSED) return;
      events.close();
      if (reconnectTimer !== undefined) return;
      const delay = reconnectDelay;
      reconnectDelay = Math.min(reconnectDelay * 2, 15_000);
      reconnectTimer = window.setTimeout(() => {
        reconnectTimer = undefined;
        connect(true);
      }, delay);
    });
  };
  connect(false);
}
