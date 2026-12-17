import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  type InfiniteData,
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { api, type ToolCallRow, type TranscriptMessage } from "../../api";
import { usePagedList } from "../../paged";
import { onSessionTail, sessionKey } from "../../live";

// Tool-call page size: bounds each /tools response; pages auto-fetch
// until the session's full set is loaded.
const TOOLS_PAGE = 500;

// The transcript pages forward through the API's from_seq/limit window (the
// server caps a single response at 1000 rows). A session can run to many
// thousands of messages, so we fetch a page at a time and append rather
// than truncating at the first thousand.
const TRANSCRIPT_PAGE = 1000;

// How far before a deep-linked message the window opens, so the target
// isn't flush against the top and there is context to scroll up into.
const ANCHOR_LEAD = 100;

// Scroll-spy write interval. history.replaceState is rate limited — Safari
// throws once a page exceeds roughly a hundred calls in thirty seconds —
// and a fast scroll through a long transcript changes the topmost row far
// more often than that. The URL only has to be right where the reader
// STOPS, so writes coalesce and the last one always lands.
const SPY_WRITE_MS = 300;

export interface TranscriptWindow {
  msgs: TranscriptMessage[];
  newestFirst: boolean;
  changeOrder: (newest: boolean, total: number) => void;
  focusSeq: number | undefined;
  /** Compact tool chips covering exactly the loaded transcript range. */
  chipRows: ToolCallRow[];
  /** The chips for the current range have answered; see the return. */
  chipsSettled: boolean;
  loading: boolean;
  /** The transcript request failed — distinct from a session with no
   *  entries, which the reader must not be told they have. */
  error: unknown;
  hasMore: boolean;
  loadingMore: boolean;
  loadMore: () => void;
  hasOlder: boolean;
  loadingOlder: boolean;
  loadOlder: () => void;
  /** Scroll-spy: point the URL at a message already on screen. */
  trackSeq: (seq: number) => void;
  /** Permalink: same, plus a copy to the clipboard. */
  copyPermalink: (seq: number) => void;
  /** Deliberate navigation from another tab; re-anchors when far away. */
  jumpToSeq: (seq: number) => void;
  /** Messages the live tail appended that the reader has not seen yet. */
  liveAdded: number;
  /** The reader has seen them (scrolled to the end). */
  ackLive: () => void;
}

interface PageParam {
  from: number;
  limit: number;
}
type TranscriptPages = InfiniteData<TranscriptMessage[] | null, PageParam>;

// useTranscriptWindow owns the paged, anchored transcript and the URL's
// ?seq. It is the whole reason the page used to be so long: the window,
// the deep-link anchoring, and the scroll-spy write-back are one mechanism
// with several entry points, and separating them from the rendering makes
// both readable.
//
// The window is anchored at a target seq. Scroll-spy rewrites ?seq as the
// reader moves, so those self-writes (tracked in lastSeqInURL) are
// distinguished from deliberate navigation — a deep link, a permalink
// opened elsewhere, or a "jump to message" from another tab. Only
// deliberate navigation re-anchors the window and re-scrolls; scroll-spy
// never does, since its target is always already in view.
export function useTranscriptWindow(
  agent: string,
  sessionId: string,
  searchSeq: number | undefined,
): TranscriptWindow {
  const navigate = useNavigate({ from: "/sessions/$agent/$sessionId" });
  const [anchor, setAnchor] = useState(() =>
    searchSeq !== undefined ? Math.max(0, searchSeq - ANCHOR_LEAD) : 0,
  );
  const [newestFirst, setNewestFirst] = useState(false);
  const [focusSeq, setFocusSeq] = useState(searchSeq);
  const lastSeqInURL = useRef<number | undefined>(searchSeq);
  // The scroll-spy's queued write (see trackSeq below).
  const pendingSeq = useRef<number | undefined>(undefined);
  const spyTimer = useRef<number | undefined>(undefined);

  const transcriptKey = useMemo(
    () => [...sessionKey(agent, sessionId), "transcript", anchor],
    [agent, sessionId, anchor],
  );
  const transcript = useInfiniteQuery({
    // The anchor is in the query key so a far jump loads the page AROUND
    // the target, never everything up to it. Page parameters carry BOTH
    // from and limit so pages tile: a fixed backward limit used to
    // re-cover most of the anchored page (anchor 400 → previous request
    // 0..999 overlapping 400..999), producing duplicate seqs and duplicate
    // virtualizer keys.
    queryKey: transcriptKey,
    queryFn: ({ pageParam }) =>
      api.transcript(agent, sessionId, {
        fromSeq: String(pageParam.from),
        limit: String(pageParam.limit),
        timeline: "true",
        thinking: "true",
      }),
    initialPageParam: { from: anchor, limit: TRANSCRIPT_PAGE },
    // A full page implies more ahead, continuing just past the last seq.
    getNextPageParam: (last, _all, lastParam) =>
      last && last.length === lastParam.limit
        ? { from: last[last.length - 1].seq + 1, limit: TRANSCRIPT_PAGE }
        : undefined,
    // Older messages: step back one page width, but never past what is
    // already loaded — the final backward page's limit is exactly the
    // uncovered gap, so it ends where the anchored page begins.
    getPreviousPageParam: (_first, _all, firstParam) => {
      if (firstParam.from <= 0) return undefined;
      const from = Math.max(0, firstParam.from - TRANSCRIPT_PAGE);
      return { from, limit: firstParam.from - from };
    },
  });

  // Defensive seq-dedupe on flatten: tiling makes overlap impossible by
  // construction, but duplicate seqs would corrupt the virtualizer's
  // keyed heights, so the invariant is enforced here too.
  const msgs = useMemo(() => {
    const seen = new Set<number>();
    const out: TranscriptMessage[] = [];
    for (const page of transcript.data?.pages ?? []) {
      for (const m of page ?? []) {
        if (!seen.has(m.seq)) {
          seen.add(m.seq);
          out.push(m);
        }
      }
    }
    return out;
  }, [transcript.data]);

  // Live tail: a session.tail change says the transcript changed from
  // from_seq on. Fetch just that suffix and swap it into the cached pages,
  // instead of refetching every loaded page. Suffixes apply one at a time,
  // in arrival order.
  const queryClient = useQueryClient();
  const [liveAdded, setLiveAdded] = useState(0);
  const tailChain = useRef(Promise.resolve());
  useEffect(() => {
    let cancelled = false;
    setLiveAdded(0);
    const applyTail = async (from: number) => {
      // A page fetch in flight would overwrite the swap with older rows.
      while (
        !cancelled &&
        queryClient.isFetching({ queryKey: transcriptKey }) > 0
      )
        await new Promise((r) => window.setTimeout(r, 200));
      if (cancelled) return;
      const data = queryClient.getQueryData<TranscriptPages>(transcriptKey);
      if (!data || data.pages.length === 0) return;
      const loaded = data.pages.flatMap((p) => p ?? []);
      const first = loaded.length ? loaded[0].seq : undefined;
      const last = loaded.length ? loaded[loaded.length - 1].seq : -1;
      const lastPage = data.pages[data.pages.length - 1] ?? [];
      const lastParam = data.pageParams[data.pageParams.length - 1];
      const atEnd = lastPage.length < lastParam.limit;
      // Past the end of a window that has not reached the end yet: the
      // reader will load it fresh when they page forward.
      if (!atEnd && from > last) return;
      let start = atEnd ? Math.min(from, last + 1) : from;
      // Rewind to the preceding loaded group's leader so server-side
      // groupTimeline keeps newly appended activity in the same turn group
      // and updates its summary (at most 24 messages back).
      for (let i = loaded.length - 1; i >= 0; i--) {
        if (loaded[i].seq < start) {
          const group = loaded[i].timeline?.group;
          if (group !== undefined && group < start) start = group;
          break;
        }
      }
      const fresh =
        (await api.transcript(agent, sessionId, {
          fromSeq: String(start),
          limit: String(TRANSCRIPT_PAGE),
          timeline: "true",
          thinking: "true",
        })) ?? [];
      if (cancelled) return;

      // Incrementally fetch only the suffix of tool chips instead of
      // re-downloading the entire loaded window on every live message.
      const keptBefore = loaded.filter((m) => m.seq < start);
      const nextFirst = keptBefore.length ? keptBefore[0].seq : fresh[0]?.seq;
      const nextLast = fresh.length
        ? fresh[fresh.length - 1].seq
        : keptBefore.length
          ? keptBefore[keptBefore.length - 1].seq
          : undefined;
      if (
        first !== undefined &&
        nextFirst === first &&
        nextLast !== undefined &&
        nextLast >= first
      ) {
        const prevChipsKey = [
          ...sessionKey(agent, sessionId),
          "toolchips",
          first,
          last,
        ];
        const prevChips = queryClient.getQueryData<ToolCallRow[] | null>(
          prevChipsKey,
        );
        if (prevChips) {
          let chipFrom = Math.max(first, Math.min(start, last + 1));
          for (const c of prevChips) {
            if (!c.status && c.messageSeq < chipFrom) {
              chipFrom = Math.max(first, c.messageSeq);
            }
          }
          const suffixChips =
            (await api.sessionTools(agent, sessionId, {
              compact: true,
              fromSeq: chipFrom,
              toSeq: nextLast,
            })) ?? [];
          if (cancelled) return;
          const seen = new Set<number>();
          const merged: ToolCallRow[] = [];
          for (const c of prevChips) {
            if (c.messageSeq < chipFrom && !seen.has(c.seq)) {
              seen.add(c.seq);
              merged.push(c);
            }
          }
          for (const c of suffixChips) {
            if (!seen.has(c.seq)) {
              seen.add(c.seq);
              merged.push(c);
            }
          }
          const nextChipsKey = [
            ...sessionKey(agent, sessionId),
            "toolchips",
            nextFirst,
            nextLast,
          ];
          queryClient.setQueryData<ToolCallRow[]>(nextChipsKey, merged);
          if (nextLast !== last) {
            queryClient.removeQueries({ queryKey: prevChipsKey, exact: true });
          }
        }
      }

      queryClient.setQueryData<TranscriptPages>(transcriptKey, (old) => {
        if (!old) return old;
        const pages: (TranscriptMessage[] | null)[] = [];
        const pageParams: PageParam[] = [];
        old.pages.forEach((page, i) => {
          const kept = (page ?? []).filter((m) => m.seq < start);
          if (kept.length > 0) {
            pages.push(kept);
            pageParams.push(old.pageParams[i]);
          }
        });
        pages.push(fresh);
        pageParams.push({ from: start, limit: TRANSCRIPT_PAGE });
        return { pages, pageParams };
      });
      const added = fresh.filter((m) => m.seq > last).length;
      if (added > 0) setLiveAdded((n) => n + added);
    };
    const unsub = onSessionTail((change) => {
      if (change.agent !== agent || change.session !== sessionId) return;
      const from = change.from_seq;
      if (from === undefined) return;
      tailChain.current = tailChain.current
        .then(() => applyTail(from))
        .catch(() => {
          if (!cancelled)
            void queryClient.invalidateQueries({ queryKey: transcriptKey });
        });
    });
    return () => {
      cancelled = true;
      unsub();
    };
  }, [agent, sessionId, transcriptKey, queryClient]);

  // The route reuses this component across sessions: reset the window when
  // the session id changes.
  useEffect(() => {
    setAnchor(
      searchSeq !== undefined ? Math.max(0, searchSeq - ANCHOR_LEAD) : 0,
    );
    setFocusSeq(searchSeq);
    lastSeqInURL.current = searchSeq;
    // A queued scroll-spy write belongs to the session that left the
    // screen; landing it here would point the new URL at the old session's
    // message.
    cancelSpy();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [agent, sessionId]);

  // Deliberate navigation to a seq (anything but our own scroll-spy write):
  // focus it, and re-anchor when the target sits outside the loaded range,
  // so a far jump loads the page around it instead of paging all the way
  // there.
  useEffect(() => {
    if (searchSeq === undefined || searchSeq === lastSeqInURL.current) return;
    lastSeqInURL.current = searchSeq;
    setFocusSeq(searchSeq);
    const first = msgs[0]?.seq;
    const last = msgs[msgs.length - 1]?.seq;
    if (first === undefined || searchSeq < first || searchSeq > last) {
      setAnchor(Math.max(0, searchSeq - ANCHOR_LEAD));
    }
  }, [searchSeq, msgs]);

  // Scroll-spy and permalinks write ?seq without re-anchoring (their target
  // is on screen); a jump from another tab writes ?seq via a plain navigate
  // so the deliberate-navigation effect above handles it.
  const putSeqInURL = useCallback(
    (seq: number, copy = false) => {
      if (!copy && lastSeqInURL.current === seq) return;
      lastSeqInURL.current = seq;
      void navigate({
        search: (prev: { tab?: string; seq?: number }) => ({ ...prev, seq }),
        replace: true,
        resetScroll: false,
      });
      if (copy) {
        const link = `${window.location.origin}${window.location.pathname}?seq=${seq}`;
        void navigator.clipboard?.writeText(link);
      }
    },
    [navigate],
  );

  // The spy's writes are throttled with a trailing edge: the reader's
  // scroll is continuous, the address bar only has to be correct once they
  // settle. A permalink click is the reader asking for a specific link, so
  // it writes at once and cancels whatever the spy had queued behind it.
  useEffect(
    () => () => {
      if (spyTimer.current !== undefined) window.clearTimeout(spyTimer.current);
    },
    [],
  );
  const trackSeq = useCallback(
    (seq: number) => {
      if (lastSeqInURL.current === seq) return;
      pendingSeq.current = seq;
      if (spyTimer.current !== undefined) return;
      spyTimer.current = window.setTimeout(() => {
        spyTimer.current = undefined;
        const next = pendingSeq.current;
        pendingSeq.current = undefined;
        if (next !== undefined) putSeqInURL(next);
      }, SPY_WRITE_MS);
    },
    [putSeqInURL],
  );
  function cancelSpy() {
    window.clearTimeout(spyTimer.current);
    spyTimer.current = undefined;
    pendingSeq.current = undefined;
  }
  function changeOrder(newest: boolean, total: number) {
    cancelSpy();
    lastSeqInURL.current = undefined;
    setFocusSeq(undefined);
    setNewestFirst(newest);
    // Keep API pages chronological. Open the last window directly instead
    // of reversing the first page or downloading the whole session.
    setAnchor(newest ? Math.max(0, total - TRANSCRIPT_PAGE) : 0);
    void navigate({ search: {}, replace: true });
  }
  const copyPermalink = useCallback(
    (seq: number) => {
      cancelSpy();
      putSeqInURL(seq, true);
    },
    [putSeqInURL],
  );
  const jumpToSeq = useCallback(
    (seq: number) => void navigate({ search: { seq }, resetScroll: false }),
    [navigate],
  );

  // Compact chips for exactly the loaded transcript range: tiny rows
  // (capped detail, no diff payloads), re-requested as the range grows.
  // The transcript never triggers the full tool list.
  const firstSeq = msgs[0]?.seq;
  const lastSeq = msgs[msgs.length - 1]?.seq;
  const chips = useQuery({
    queryKey: [...sessionKey(agent, sessionId), "toolchips", firstSeq, lastSeq],
    queryFn: () =>
      api.sessionTools(agent, sessionId, {
        compact: true,
        fromSeq: firstSeq,
        toSeq: lastSeq,
      }),
    enabled: firstSeq !== undefined,
    placeholderData: (prev) => prev,
  });

  const { fetchNextPage, fetchPreviousPage } = transcript;
  const loadMore = useCallback(() => void fetchNextPage(), [fetchNextPage]);
  const loadOlder = useCallback(
    () => void fetchPreviousPage(),
    [fetchPreviousPage],
  );
  const ackLive = useCallback(() => setLiveAdded(0), []);

  return {
    msgs,
    newestFirst,
    changeOrder,
    focusSeq,
    chipRows: chips.data ?? [],
    // The chips for the CURRENT range have answered (a failure counts: the
    // rows will not grow any further). Placeholder rows from the previous
    // range do not.
    chipsSettled: chips.isFetched && !chips.isPlaceholderData,
    loading: transcript.isLoading,
    error: transcript.error,
    hasMore: transcript.hasNextPage,
    loadingMore: transcript.isFetchingNextPage,
    loadMore,
    hasOlder: transcript.hasPreviousPage,
    loadingOlder: transcript.isFetchingPreviousPage,
    loadOlder,
    trackSeq,
    copyPermalink,
    jumpToSeq,
    liveAdded,
    ackLive,
  };
}

// useSessionTools loads the FULL tool rows, and only once a tab that needs
// them has been opened — never on transcript mount, which is served by the
// compact chips above. Rows carry no diff payloads, so excerpts still load
// per expansion.
export function useSessionTools(
  agent: string,
  sessionId: string,
  wanted: boolean,
): {
  rows: ToolCallRow[];
  loading: boolean;
  error: unknown;
  requested: boolean;
} {
  const [requested, setRequested] = useState(wanted);
  useEffect(() => {
    if (wanted) setRequested(true);
  }, [wanted]);

  const tools = usePagedList(
    [...sessionKey(agent, sessionId), "tools"],
    (offset) =>
      api.sessionTools(agent, sessionId, { limit: TOOLS_PAGE, offset }),
    TOOLS_PAGE,
    { enabled: requested },
  );

  // Unlike the browse pages, this one runs itself to completion: the tabs
  // show counts and group by file, both of which need every row. Stop on
  // error so a failing page 2+ does not spin in an infinite retry loop.
  const { hasNextPage, isFetchingNextPage, fetchNextPage, error } = tools;
  useEffect(() => {
    if (requested && hasNextPage && !isFetchingNextPage && !error)
      fetchNextPage();
  }, [requested, hasNextPage, isFetchingNextPage, fetchNextPage, error]);

  return {
    rows: tools.rows,
    loading: requested && !tools.error && (tools.isLoading || hasNextPage),
    // A failed tool fetch must not read as "no tool calls recorded".
    error: tools.error,
    // Whether the rows exist YET is a fact the tab bar needs: a count of
    // zero before the fetch has been asked for is not a count, it is a
    // wrong answer.
    requested,
  };
}
