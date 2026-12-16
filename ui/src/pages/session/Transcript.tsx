import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useHighlight } from "../../highlight";
import { useRowWindow } from "../../windowed";
import {
  fmtCount,
  plural,
  shortPath,
  type ToolCallRow,
  messageImageUrl,
  type TranscriptMessage,
} from "../../api";
import { fullWhen, localClock } from "../../time";
import type { TranscriptWindow } from "./useSessionData";
import {
  EmptyNote,
  LoadError,
  Modal,
  AgentIcon,
  PALETTE_KEY,
  Segmented,
  SkeletonRows,
  openPalette,
  useDebounced,
  useSlashFocus,
  useToggleSet,
} from "../../ui";
import { NextFailure, PositionSlider } from "./Navigation";
import { CallLinks } from "./Trace";
import { isCodeKind, ToolExpansion } from "./ToolExpansion";

import {
  activityIndex,
  isPrompt,
  matches,
  speech,
  type Lens,
} from "./timeline";

// Scrubber bucket count — see the component below.
const SCRUB_BUCKETS = 160;

export function Transcript({
  agent,
  sessionId,
  total,
  transcript,
}: {
  agent: string;
  sessionId: string;
  /** The session's message count, which exceeds what is loaded. */
  total: number;
  transcript: TranscriptWindow;
}) {
  const {
    msgs,
    newestFirst,
    changeOrder,
    chipRows: tools,
    chipsSettled,
    focusSeq,
    loading,
    error,
    hasMore,
    loadingMore,
    loadMore: onLoadMore,
    hasOlder,
    loadingOlder,
    loadOlder: onLoadOlder,
    trackSeq: onScrollSeq,
    copyPermalink: onPermalink,
    liveAdded,
    ackLive,
  } = transcript;
  const [gallery, setGallery] = useState<Gallery | null>(null);
  const image = gallery?.photos[gallery.index];
  function stepPhoto(delta: number) {
    setGallery(
      (current) =>
        current && {
          ...current,
          index:
            (current.index + delta + current.photos.length) %
            current.photos.length,
        },
    );
  }
  const [treeView, setTreeView] = useState(false);
  const [lens, setLens] = useState<Lens>("all");
  const [find, setFind] = useState("");
  const [copiedSeq, setCopiedSeq] = useState<number | null>(null);
  const findBox = useRef<HTMLInputElement>(null);
  useSlashFocus(findBox);
  const [expanded, setExpanded] = useState(new Set<number>());
  const [selectedCall, setSelectedCall] = useState<number>();
  const [openMeta, toggleMeta] = useToggleSet<number>();
  // Thinking starts folded: it is usually longer than the reply it led to.
  // Held at the list level for the same reason as the two sets beside it.
  const [openThinking, toggleThinking] = useToggleSet<number>();
  // Which tool chips are expanded, keyed by call seq. This lives at the
  // LIST level, not inside the row: rows are virtualized, so state held in
  // one unmounts the moment the reader scrolls it off screen — an opened
  // diff collapsed itself behind their back and re-fetched its payload on
  // the way back up.
  const [openTools, toggleTool] = useToggleSet<number>();
  const [lastFailure, setLastFailure] = useState<number>();
  const container = useRef<HTMLDivElement>(null);
  const depths = useMemo(() => computeDepths(msgs), [msgs]);
  const toolsByMsg = useMemo(() => {
    const map = new Map<number, ToolCallRow[]>();
    for (const t of tools) {
      const list = map.get(t.messageSeq) ?? [];
      list.push(t);
      map.set(t.messageSeq, list);
    }
    return map;
  }, [tools]);

  // Count only calls in the loaded window. A page may start midway
  // through a turn, before its first visible prompt.
  const prompts = useMemo(() => {
    const turns: {
      seq: number;
      text: string;
      createdAt: string;
      calls: number;

      failed: number;
      changes: ToolCallRow[];
    }[] = [];
    for (const m of msgs) {
      if (isPrompt(m)) {
        turns.push({
          seq: m.seq,
          text: m.text.trim() || "Image only",
          createdAt: m.createdAt,
          calls: 0,

          failed: 0,
          changes: [],
        });
      }
      const turn = turns.at(-1);
      const calls = toolsByMsg.get(m.seq);
      if (turn && calls) {
        turn.calls += calls.length;
        for (const c of calls) {
          if (c.status === "error") turn.failed++;
          if (
            c.status === "error" ||
            c.kind === "file_edit" ||
            c.kind === "file_write"
          )
            turn.changes.push(c);
        }
      }
    }
    return newestFirst ? turns.toReversed() : turns;
  }, [msgs, toolsByMsg, newestFirst]);

  const { groups, results } = useMemo(
    () => activityIndex(msgs, toolsByMsg),
    [msgs, toolsByMsg],
  );
  const needle = useDebounced(find.trim().toLowerCase(), 200);
  const folding = lens === "all" && !needle && !treeView;
  const brief = lens === "talk" || lens === "prompts";
  const visible = useMemo(() => {
    const filtered = msgs.filter((m) => {
      if (!folding) return matches(m, lens, needle, toolsByMsg.get(m.seq));
      const key = m.timeline?.group ?? m.seq;
      return key === m.seq || expanded.has(key);
    });
    return newestFirst ? filtered.toReversed() : filtered;
  }, [msgs, folding, expanded, lens, needle, toolsByMsg, newestFirst]);
  const filteredOut = folding ? 0 : msgs.length - visible.length;
  const disclosure = useRef<{ id: string; top: number } | null>(null);
  useLayoutEffect(() => {
    const prev = disclosure.current;
    if (!prev) return;
    disclosure.current = null;
    const next = document.getElementById(prev.id);
    if (next) {
      window.scrollBy(0, next.getBoundingClientRect().top - prev.top);
      next.focus({ preventScroll: true });
    }
  }, [expanded]);

  // Rows are keyed by seq so measured heights survive page prepends. The
  // transcript uses the hook rather than WindowedList because it needs the
  // virtualizer itself: the visible range drives infinite scroll in both
  // directions, and deep links scroll a specific index into view.
  const { listRef, virtualizer, virtualItems } = useRowWindow<
    TranscriptMessage,
    HTMLOListElement
  >(visible, (m) => m.seq, 96);
  const range = virtualizer.range;
  // Highlight re-runs as the mounted window moves — freshly mounted rows
  // need their code blocks processed (already-highlighted ones are
  // skipped by the :not([data-hl]) selector).
  useHighlight(container, [
    visible,
    virtualItems[0]?.key,
    virtualItems[virtualItems.length - 1]?.key,
  ]);

  // Scroll-spy state, declared before the scrolls that have to silence it.
  // `userScrolled` gates the spy on a real reader gesture so a fresh page
  // load never injects ?seq=0; `spyResumeAt` is the quiet window around a
  // scroll WE caused — a deep link, a permalink, a scrubber jump — during
  // which the resulting scroll events are ours, not the reader's.
  const userScrolled = useRef(false);
  const [readingSeq, setReadingSeq] = useState(focusSeq);
  const spyResumeAt = useRef(0);
  const quietSpy = (ms = 800) => {
    spyResumeAt.current = Date.now() + ms;
  };

  // Deep link (?seq=N): scroll the target into view once, when it first
  // lands in the loaded window. A ref (not state) gates it so later page
  // loads don't yank the reader back to the anchor. focusDone also unlocks
  // the older-direction observer, so the anchored page settles before we
  // start auto-filling context above it.
  // focusDone is both halves of the gate: "the deep link has been
  // scrolled to" and "the older-direction auto-fill may start". With no
  // deep link there is nothing to wait for, so it begins true.
  const [focusDone, setFocusDone] = useState(focusSeq === undefined);
  useEffect(() => {
    setFocusDone(focusSeq === undefined);
    setReadingSeq(focusSeq);
  }, [focusSeq]);
  useLayoutEffect(() => {
    // Wait for the range's tool chips: they arrive after the messages and
    // grow every row they land in, so an anchor taken before them was
    // pushed off screen by thousands of pixels of chips above it.
    if (
      focusSeq === undefined ||
      focusDone ||
      loading ||
      (msgs.length > 0 && !chipsSettled)
    )
      return;
    const group = msgs.find((m) => m.seq === focusSeq)?.timeline?.group;
    if (folding && group !== undefined && !expanded.has(group)) {
      setExpanded(new Set(expanded).add(group));
      return;
    }
    const idx = visible.findIndex((m) => m.seq === focusSeq);
    if (idx < 0) {
      // Target seq is absent from the settled window (out-of-range link or
      // hidden by the active lens/filter); release the gate so older pages
      // can still auto-load.
      setFocusDone(true);
      return;
    }
    quietSpy();
    const target = document.getElementById(`seq-${focusSeq}`);
    const row =
      target?.querySelector(`[data-call="${selectedCall}"]`) ?? target;
    if (row) {
      // A folded page can have just a handful of tall rows before the
      // target. Wait for their actual heights, not the initial estimates.
      if (
        virtualItems.some((item) => {
          if (item.index >= idx) return false;
          const el = document.getElementById(`seq-${item.key}`);
          return el && Math.abs(el.offsetHeight - item.size) > 1;
        })
      )
        return;
      // Align the mounted row before paint, then release the gate in the
      // same layout commit. A delayed retry loop can steal the reader's
      // first scroll after the target appears.
      row.scrollIntoView({
        block: row.clientHeight > window.innerHeight ? "start" : "center",
        behavior: "instant",
      });
      setFocusDone(true);
    } else {
      // Estimated scrolling only mounts the target. The next mounted
      // window completes positioning against its actual DOM geometry.
      virtualizer.scrollToIndex(idx, { align: "center" });
    }
    // quietSpy only touches a ref; window edges identify newly mounted rows.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    focusSeq,
    focusDone,
    loading,
    msgs,
    selectedCall,
    expanded,
    folding,
    chipsSettled,
    visible,
    virtualizer,
    virtualItems,
    virtualizer.options.scrollMargin,
  ]);

  // Only the visual direction changes. The cache and live updates always
  // page forward towards larger seqs.
  const above = newestFirst ? hasMore : hasOlder;
  const below = newestFirst ? hasOlder : hasMore;
  const loadingAbove = newestFirst ? loadingMore : loadingOlder;
  const loadingBelow = newestFirst ? loadingOlder : loadingMore;
  const fetchAbove = newestFirst ? onLoadMore : onLoadOlder;
  const fetchBelow = newestFirst ? onLoadOlder : onLoadMore;
  const beforePrepend = useRef<number | null>(null);
  const loadAbove = useCallback(() => {
    if (loadingAbove) return;
    beforePrepend.current = document.documentElement.scrollHeight;
    fetchAbove();
  }, [loadingAbove, fetchAbove]);
  useLayoutEffect(() => {
    if (beforePrepend.current === null) return;
    const delta = document.documentElement.scrollHeight - beforePrepend.current;
    beforePrepend.current = null;
    if (delta > 0) window.scrollBy(0, delta);
  }, [msgs]);

  // Keep the buttons as an accessible fallback for automatic paging.
  const rangeStart = range?.startIndex;
  const rangeEnd = range?.endIndex;
  useEffect(() => {
    if (!below || loadingBelow || rangeEnd === undefined) return;
    if (rangeEnd >= visible.length - 8) fetchBelow();
  }, [below, loadingBelow, rangeEnd, visible.length, fetchBelow]);
  useEffect(() => {
    if (!above || !focusDone || rangeStart === undefined) return;
    // The virtual range can lag a programmatic scroll by a frame. Check
    // the real list position too, or releasing the focus gate can prepend
    // old pages while the reader is already at the middle-of-session target.
    const top = listRef.current?.getBoundingClientRect().top;
    if (rangeStart <= 4 && top !== undefined && top >= -window.innerHeight) {
      loadAbove();
    }
  }, [above, focusDone, rangeStart, loadAbove, listRef]);

  // Scroll-spy: keep the URL pointed at the topmost message in view so the
  // address bar is always a shareable link to the reader's spot. During a
  // quiet window the scroll is one we caused, so neither half of the spy
  // engages — the flag stays down and no URL is written. (The write itself
  // is throttled in useTranscriptWindow: one replaceState per topmost row
  // walks straight into Safari's rate limit on a fast scroll.)
  useEffect(() => {
    const onScroll = () => {
      if (Date.now() < spyResumeAt.current) return;
      userScrolled.current = true;
      setReadingSeq(undefined);
    };
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => window.removeEventListener("scroll", onScroll);
  }, []);
  useEffect(() => {
    if (rangeStart === undefined) return;
    if (!userScrolled.current || Date.now() < spyResumeAt.current) return;
    const m = visible[rangeStart];
    if (m) onScrollSeq(m.seq);
  }, [rangeStart, visible, onScrollSeq]);

  // Live tail: a reader at the end follows new messages; anyone else gets
  // a button, never a jump. "At the end" is measured on every scroll, so
  // it describes the page BEFORE the new rows grew it.
  const atEnd = useRef(true);
  const ackLiveRef = useRef(ackLive);
  ackLiveRef.current = ackLive;
  useEffect(() => {
    const measure = () => {
      const doc = document.documentElement;
      atEnd.current = newestFirst
        ? (listRef.current?.getBoundingClientRect().top ?? 0) >= 0
        : window.innerHeight + window.scrollY >= doc.scrollHeight - 200;
      if (atEnd.current) ackLiveRef.current();
    };
    measure();
    window.addEventListener("scroll", measure, { passive: true });
    window.addEventListener("resize", measure);
    return () => {
      window.removeEventListener("scroll", measure);
      window.removeEventListener("resize", measure);
    };
  }, [newestFirst, listRef]);
  const toEnd = () => {
    quietSpy();
    if (newestFirst) window.scrollTo(0, 0);
    else virtualizer.scrollToIndex(visible.length - 1, { align: "end" });
    ackLive();
  };
  useLayoutEffect(() => {
    if (liveAdded > 0 && atEnd.current && !hasMore) toEnd();
    // toEnd reads the current list; liveAdded is the trigger.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [liveAdded]);

  const copyPermalink = (seq: number) => {
    quietSpy();
    onPermalink(seq);
    setCopiedSeq(seq);
    window.setTimeout(
      () => setCopiedSeq((cur) => (cur === seq ? null : cur)),
      1200,
    );
  };

  // A centered jump can leave the preceding prompt at the top of the window.
  const topSeq = readingSeq ?? visible[rangeStart ?? 0]?.seq ?? 0;
  const activeIndex = newestFirst
    ? prompts.findIndex((m) => m.seq <= topSeq)
    : prompts.findLastIndex((m) => m.seq <= topSeq);
  const startPrompt = Math.max(
    0,
    Math.min(activeIndex - 3, prompts.length - 8),
  );
  const activePrompt = prompts[activeIndex];
  const failures = tools.filter((t) => t.status === "error");
  if (newestFirst) failures.reverse();
  const jumpPrompt = (seq: number) => {
    setLens("all");
    setFind("");
    setReadingSeq(seq);
    if (seq === focusSeq) setFocusDone(false);
    transcript.jumpToSeq(seq);
  };
  function revealCall(t: ToolCallRow) {
    setSelectedCall(t.seq);
    if (!openTools.has(t.seq)) toggleTool(t.seq);
    if (t.status === "error") setLastFailure(t.seq);
    jumpPrompt(t.messageSeq);
  }
  return (
    <div ref={container}>
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <span className="font-mono text-meta text-ink-faint">
          {total > msgs.length
            ? `${fmtCount(msgs.length)} of ${fmtCount(total)} messages`
            : plural(total, "message")}

          {filteredOut > 0 && ` · ${fmtCount(filteredOut)} filtered out`}
        </span>
        <div className="ml-auto flex min-w-0 max-w-full flex-wrap items-center gap-2">
          {!brief && chipsSettled && failures.length > 0 && (
            <NextFailure
              count={failures.length}
              label="Next failed call"
              onJump={() =>
                revealCall(
                  failures[
                    (failures.findIndex((t) => t.seq === lastFailure) + 1) %
                      failures.length
                  ],
                )
              }
            />
          )}
          <select
            aria-label="Message order"
            value={newestFirst ? "newest" : "oldest"}
            onChange={(e) => {
              quietSpy();
              setReadingSeq(undefined);
              userScrolled.current = false;
              beforePrepend.current = null;
              changeOrder(e.currentTarget.value === "newest", total);
            }}
            className="trace-field"
          >
            <option value="oldest">Oldest first</option>
            <option value="newest">Newest first</option>
          </select>
          {prompts.length > 0 && (
            <select
              aria-label="Jump to prompt"
              value=""
              className="trace-field min-w-0 max-sm:flex-1 sm:w-44"
              onChange={(e) => jumpPrompt(Number(e.currentTarget.value))}
            >
              <option value="" disabled>
                {prompts.length} loaded prompts
              </option>
              {prompts.map((m) => (
                <option key={m.seq} value={m.seq}>
                  #{m.seq} · {m.text.slice(0, 100)}
                </option>
              ))}
            </select>
          )}
          {!brief &&
            msgs.some(
              (m) => m.timeline?.type === "command" || m.kind === "compaction",
            ) && (
              <select
                className="trace-field w-28"
                value=""
                aria-label="Jump to command or compaction"
                onChange={(e) => jumpPrompt(Number(e.currentTarget.value))}
              >
                <option disabled value="">
                  Milestones
                </option>
                {msgs
                  .filter(
                    (m) =>
                      m.timeline?.type === "command" || m.kind === "compaction",
                  )
                  .map((m) => (
                    <option key={m.seq} value={m.seq}>
                      #{m.seq} · {m.timeline?.label} {m.text.slice(0, 60)}
                    </option>
                  ))}
              </select>
            )}
          <input
            ref={findBox}
            value={find}
            onChange={(e) => setFind(e.target.value)}
            placeholder="Find in session…"
            aria-label="Find in loaded transcript"
            title="Press / to focus"
            className="trace-field w-36 grow sm:grow-0"
          />
          <Segmented
            className="order-first max-sm:w-full max-sm:[&>button]:flex-1 max-sm:[&>button]:px-1"
            label="Transcript lens"
            value={lens}
            onChange={setLens}
            options={[
              { value: "all", label: "All" },
              { value: "talk", label: "Talk" },
              { value: "prompts", label: "Prompts" },
              { value: "tools", label: "Tools" },
              { value: "events", label: "Events" },
            ]}
          />
          <button
            type="button"
            onClick={() => setTreeView((v) => !v)}
            aria-pressed={treeView}
            className="trace-action"
          >
            tree
          </button>
        </div>
      </div>
      {/* The find box searches the LOADED window, not the whole session —
          saying so is the difference between a filter and a lie. */}
      {needle && (
        <p className="mb-2 font-mono text-micro text-ink-faint">
          Searching the {fmtCount(msgs.length)} loaded messages. Use{" "}
          {/* The needle travels. The escape hatch used to open an empty
              palette, so taking it meant typing the same query a second
              time — the /search doorway has carried its query for as long
              as it has existed. */}
          <button
            type="button"
            onClick={() => openPalette(find.trim())}
            className="text-accent hover:underline"
          >
            {PALETTE_KEY} search
          </button>{" "}
          to cover every session.
        </p>
      )}
      {above && (
        <div className="mb-3 flex justify-center">
          <button
            onClick={loadAbove}
            disabled={loadingAbove}
            className="trace-action px-3"
          >
            {loadingAbove
              ? "Loading…"
              : newestFirst
                ? "Load newer"
                : "Load older"}
          </button>
        </div>
      )}
      <div>
        <div className="z-10 mb-1 border-b border-edge bg-surface py-1 sm:sticky sm:top-14">
          {prompts.length > 0 && (
            <nav aria-label="Loaded prompts">
              <div className="flex items-center gap-1">
                {prompts.slice(startPrompt, startPrompt + 8).map((m) => (
                  <button
                    type="button"
                    className="min-w-0 flex-1 rounded-control border border-transparent px-1 py-1 text-left text-meta text-ink-faint hover:text-ink aria-pressed:border-accent/40 aria-pressed:bg-accent/5 aria-pressed:text-ink"
                    key={m.seq}
                    title={m.text.slice(0, 160)}
                    aria-pressed={activePrompt === m}
                    onClick={() => jumpPrompt(m.seq)}
                  >
                    <span className="hidden truncate sm:block">
                      {m.text.slice(0, 120)}
                    </span>
                    <span className="block truncate text-center font-mono text-micro sm:text-left">
                      #{m.seq}
                      {!brief && chipsSettled && m.calls > 0 && (
                        <span className="hidden lg:inline">
                          {" "}
                          · {plural(m.calls, "tool")}
                          {m.failed > 0 && (
                            <span className="text-warn">
                              {" "}
                              · {m.failed} failed
                            </span>
                          )}
                        </span>
                      )}
                    </span>
                  </button>
                ))}
              </div>
              {!brief &&
                chipsSettled &&
                prompts.some((p) => p.changes.length > 0) && (
                  <div className="hidden h-6 items-center gap-3 overflow-x-auto font-mono text-micro whitespace-nowrap text-ink-faint xl:flex">
                    <span>
                      {activePrompt?.changes.length
                        ? "In this turn"
                        : activePrompt
                          ? plural(activePrompt.calls, "recorded call")
                          : "Before first prompt"}
                    </span>
                    {activePrompt?.changes.map((t) => (
                      <button
                        type="button"
                        className={`max-w-60 shrink-0 truncate hover:underline ${t.status === "error" ? "text-warn" : ""}`}
                        key={t.seq}
                        onClick={() => revealCall(t)}
                      >
                        {t.status === "error" ? "Failed" : "Change"} ·{" "}
                        {t.detail || t.name} ↗
                      </button>
                    ))}
                  </div>
                )}
            </nav>
          )}
          <Scrubber
            msgs={visible}
            toolsByMsg={toolsByMsg}
            rangeStart={rangeStart}
            rangeEnd={rangeEnd}
            onJump={(i) => {
              quietSpy();
              setReadingSeq(visible[i]?.seq);
              virtualizer.scrollToIndex(i, { align: "center" });
            }}
          />
        </div>
        <ol
          ref={listRef}
          className="relative mx-auto max-w-[68rem] min-w-0 px-1"
          style={{ height: virtualizer.getTotalSize() }}
        >
          {virtualItems.map((vi) => {
            const m = visible[vi.index];
            const inspecting = lens === "tools" || lens === "events";
            const msgTools =
              lens === "events" ? [] : (toolsByMsg.get(m.seq) ?? []);
            const isUser = !inspecting && isPrompt(m);
            const t = m.timeline;
            const key = t?.group ?? m.seq;
            const group = groups.get(key);
            const calls = group?.calls ?? [];
            const failed = calls.filter((c) => c.status === "error");
            const label = [
              calls.length ? plural(calls.length, "call") : "",
              t?.summary,
            ]
              .filter(Boolean)
              .join(" · ");
            const speaking = !inspecting && speech(m);
            const details = !brief && (!folding || expanded.has(key));
            const leader =
              folding &&
              key === m.seq &&
              (label || !speaking || (group?.size ?? 0) > 1);
            const activity = leader && (
              <div className="flex items-baseline gap-2 text-meta text-ink-faint">
                <button
                  type="button"
                  className="min-w-0 py-1 text-left wrap-anywhere hover:text-ink"
                  id={`activity-${key}`}
                  aria-expanded={details}
                  onClick={(e) => {
                    quietSpy();
                    const button = e.currentTarget;
                    disclosure.current = {
                      id: button.id,
                      top: button.getBoundingClientRect().top,
                    };
                    const next = new Set(expanded);
                    if (details) next.delete(key);
                    else next.add(key);
                    setExpanded(next);
                  }}
                >
                  <span aria-hidden>{details ? "▾" : "▸"}</span>{" "}
                  {label || "Activity"}
                </button>
                {t?.alert && <span className="text-warn">{t.alert}</span>}
                {failed.length > 0 && (
                  <button
                    type="button"
                    className="shrink-0 text-warn hover:underline"
                    onClick={() => revealCall(failed[0])}
                  >
                    {failed.length} failed ↗
                  </button>
                )}
              </div>
            );
            const images = (
              entry: TranscriptMessage,
              origin?: "result" | "user",
            ) => (
              <MessageImages
                key={entry.seq}
                agent={agent}
                sessionId={sessionId}
                m={entry}
                origin={origin}
                onOpen={setGallery}
              />
            );
            const thinking = (text: string) => (
              <Thinking
                text={text}
                open={
                  openThinking.has(m.seq) ||
                  Boolean(needle && text.toLowerCase().includes(needle))
                }
                onToggle={() => toggleThinking(m.seq)}
              />
            );
            const callList = (list: ToolCallRow[]) => (
              <MessageTools
                agent={agent}
                sessionId={sessionId}
                tools={list}
                open={openTools}
                onToggle={toggleTool}
                selected={selectedCall}
                needle={needle}
                result={(id, excerpt) =>
                  results.get(id)?.map((r) => (
                    <div key={r.seq}>
                      {!!r.images?.length && images(r, "result")}
                      {r.timeline?.type === "result" &&
                        r.text &&
                        r.text.trim() !== excerpt?.trim() && (
                          <details>
                            <summary className="trace-meta cursor-pointer">
                              Archived output · #{r.seq}
                            </summary>
                            <Excerpt text={r.text} />
                          </details>
                        )}
                    </div>
                  ))
                }
              />
            );
            const ordered =
              details &&
              !inspecting &&
              t?.parts &&
              t.parts.filter((p) => p.type === "call").length ===
                msgTools.length
                ? t.parts
                : null;
            const attached =
              t?.resultOf !== undefined &&
              openTools.has(t.resultOf) &&
              folding &&
              expanded.has(key) &&
              calls.some((c) => c.seq === t.resultOf);
            const showHeader = details || speaking;
            let position = 0;
            return (
              <li
                key={vi.key}
                id={`seq-${m.seq}`}
                data-index={vi.index}
                ref={virtualizer.measureElement}
                className="absolute top-0 left-0 w-full scroll-mt-44"
                style={{
                  transform: `translateY(${vi.start - virtualizer.options.scrollMargin}px)`,
                }}
              >
                <div
                  style={
                    treeView
                      ? {
                          marginLeft: `${Math.min(depths.get(m.seq) ?? 0, 8) * 10}px`,
                        }
                      : undefined
                  }
                  data-speech={speaking}
                  data-prompt={isUser}
                  data-focus={m.seq === focusSeq}
                  className={`timeline-entry ${speaking ? "pt-5 pb-3" : "py-1"} ${m.isSidechain && !treeView ? "ml-4" : ""}`}
                >
                  {details && activity}
                  {showHeader && (
                    <div className="timeline-byline mb-1 flex min-w-0 flex-wrap items-baseline gap-x-2 font-mono text-meta text-ink-faint">
                      <span
                        className={
                          isUser ? "font-medium text-accent" : "text-ink-dim"
                        }
                      >
                        {m.isSidechain ? "↳ " : ""}
                        {isUser ? (
                          "You"
                        ) : speaking ? (
                          <AgentIcon agent={agent} />
                        ) : (
                          t?.label || m.role
                        )}
                      </span>
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          copyPermalink(m.seq);
                        }}
                        title="Copy link to this message"
                        className={`shrink-0 tabular-nums ${
                          copiedSeq === m.seq ? "text-ok" : "hover:text-accent"
                        }`}
                      >
                        {copiedSeq === m.seq ? "link copied ✓" : `#${m.seq}`}
                      </button>
                      {m.createdAt && (
                        <time
                          dateTime={m.createdAt}
                          title={fullWhen(m.createdAt)}
                          className="shrink-0 tabular-nums"
                        >
                          {localClock(m.createdAt)}
                        </time>
                      )}
                      {details && t?.effort && <span>{t.effort}</span>}
                      {details && m.model && (
                        <span className="min-w-0 truncate">{m.model}</span>
                      )}
                      {details && t?.resultOf !== undefined && (
                        <span>Result of call #{t.resultOf}</span>
                      )}
                    </div>
                  )}
                  {details && lens !== "tools" && t?.context && (
                    <Excerpt text={t.context} />
                  )}
                  {ordered ? (
                    ordered.map((p, i) => (
                      <div key={i}>
                        {p.type === "call" ? (
                          callList([msgTools[position++]])
                        ) : p.type === "thinking" ? (
                          thinking(p.text ?? "")
                        ) : p.html ? (
                          <div
                            className="prose-msg measure timeline-speech"
                            data-prompt={isUser}
                            dangerouslySetInnerHTML={{ __html: p.html }}
                          />
                        ) : (
                          <div
                            className="measure timeline-speech whitespace-pre-wrap"
                            data-prompt={isUser}
                          >
                            {p.text}
                          </div>
                        )}
                      </div>
                    ))
                  ) : (
                    <>
                      {details &&
                        !inspecting &&
                        m.thinking &&
                        thinking(m.thinking)}
                      {speaking &&
                        m.text.trim() !== "" &&
                        (m.html ? (
                          <div
                            className="prose-msg measure timeline-speech"
                            data-prompt={isUser}
                            dangerouslySetInnerHTML={{ __html: m.html }}
                          />
                        ) : (
                          <div
                            className="measure timeline-speech whitespace-pre-wrap"
                            data-prompt={isUser}
                          >
                            {m.text}
                          </div>
                        ))}
                      {details && !speech(m) && m.text && !attached && (
                        <Excerpt
                          text={m.text}
                          limit={m.kind === "compaction" ? 600 : 1600}
                        />
                      )}
                      {details && msgTools.length > 0 && callList(msgTools)}
                    </>
                  )}
                  {isUser && images(m, "user")}
                  {details &&
                    !attached &&
                    images(m, isPrompt(m) ? "result" : undefined)}
                  {details && lens !== "tools" && t?.events && (
                    <div className="text-meta wrap-anywhere text-ink-dim">
                      {t.events
                        .slice(0, openMeta.has(m.seq) || needle ? undefined : 6)
                        .map((e, i) => (
                          <div key={i} className="py-1">
                            {e.kind === "compaction" && m.kind === "compaction"
                              ? ""
                              : e.kind.replaceAll("_", " ") + " "}
                            {[
                              e.label,
                              e.status,
                              e.at && localClock(e.at),
                              e.durationMs != null ? `${e.durationMs} ms` : "",
                              e.detail !== m.text ? e.detail : "",
                            ]
                              .filter(Boolean)
                              .join(" · ")}
                          </div>
                        ))}
                      {t.events.length > 6 && !needle && (
                        <button
                          className="trace-link"
                          aria-expanded={openMeta.has(m.seq)}
                          onClick={() => toggleMeta(m.seq)}
                        >
                          {openMeta.has(m.seq)
                            ? "Show fewer"
                            : `Show all ${t.events.length} events`}
                        </button>
                      )}
                    </div>
                  )}
                  {!details && activity}
                </div>
              </li>
            );
          })}
        </ol>
      </div>
      {liveAdded > 0 && (
        <div className="pointer-events-none sticky bottom-4 z-10 flex justify-center">
          <button
            type="button"
            onClick={toEnd}
            className="pointer-events-auto rounded-full border border-edge-strong bg-surface-2 px-3 py-1.5 font-mono text-xs text-ink shadow-md hover:bg-surface-1"
          >
            {newestFirst ? "↑" : "↓"} {plural(liveAdded, "new message")}
          </button>
        </div>
      )}
      {below && (
        <div className="mt-3 flex justify-center">
          <button
            onClick={fetchBelow}
            disabled={loadingBelow}
            className="trace-action px-3"
          >
            {loadingBelow
              ? "Loading…"
              : `Load ${newestFirst ? "older" : "newer"} — ${msgs.length} of ${total}`}
          </button>
        </div>
      )}
      {loading && msgs.length === 0 && <SkeletonRows rows={6} />}
      {/* A failed transcript load is not an empty session. */}
      {error != null && <LoadError error={error} />}
      {!loading && !error && msgs.length === 0 && (
        <EmptyNote>No transcript entries.</EmptyNote>
      )}
      {/* A live update can recycle the originating row while the image is open. */}
      {gallery && image && (
        <Modal
          label={image.alt}
          className="trace-card m-auto max-h-[95dvh] max-w-[95vw] text-ink shadow-xl backdrop:bg-black/80"
          onDismiss={() => setGallery(null)}
        >
          <div
            className="flex flex-wrap items-center gap-3 p-3 text-xs"
            onKeyDown={(e) => {
              if (e.key === "ArrowLeft") stepPhoto(-1);
              if (e.key === "ArrowRight") stepPhoto(1);
            }}
          >
            <span className="trace-meta mr-auto">{image.alt}</span>
            {gallery.photos.length > 1 && (
              <>
                <button
                  type="button"
                  className="trace-action"
                  aria-label="Previous image"
                  onClick={() => stepPhoto(-1)}
                >
                  ←
                </button>
                {gallery.index + 1} / {gallery.photos.length}
                <button
                  type="button"
                  className="trace-action"
                  aria-label="Next image"
                  onClick={() => stepPhoto(1)}
                >
                  →
                </button>
              </>
            )}
            <a
              className="trace-link"
              href={image.src}
              target="_blank"
              rel="noreferrer"
            >
              Open original
            </a>
            <button
              type="button"
              className="trace-action px-3 py-1"
              onClick={() => setGallery(null)}
            >
              Close
            </button>
          </div>
          <img
            className="mx-auto max-h-[80dvh] max-w-full object-contain"
            src={image.src}
            alt={image.alt}
          />
        </Modal>
      )}
    </div>
  );
}
function Excerpt({ text, limit = 1600 }: { text: string; limit?: number }) {
  const [end, setEnd] = useState(limit);
  return (
    <div className="my-1 min-w-0 text-ink-dim">
      <pre className="max-h-96 overflow-auto text-data wrap-anywhere whitespace-pre-wrap">
        {text.slice(0, end)}
      </pre>
      {text.length > end && (
        <button
          className="trace-link text-meta"
          onClick={() => setEnd(end + limit)}
        >
          Show more
        </button>
      )}
    </div>
  );
}

type Gallery = { photos: { src: string; alt: string }[]; index: number };
// Thinking is the model's reasoning, folded to one dim line until opened.
function Thinking({
  text,
  open,
  onToggle,
}: {
  text: string;
  open: boolean;
  onToggle: () => void;
}) {
  return (
    <div className="mb-2">
      <button
        type="button"
        onClick={onToggle}
        aria-expanded={open}
        className="flex w-full min-w-0 items-baseline gap-2 text-left font-mono text-meta text-ink-faint hover:text-ink-dim"
      >
        <span className="shrink-0 text-ink-faint">
          {open ? "▾" : "▸"} thinking
        </span>
        {!open && (
          <span className="min-w-0 truncate italic">{text.split("\n")[0]}</span>
        )}
      </button>
      {open && (
        <div className="measure mt-1 border-l-2 border-edge pl-3 text-sm leading-relaxed whitespace-pre-wrap text-ink-dim italic">
          {text}
        </div>
      )}
    </div>
  );
}

// MessageImages shows an entry's images (pasted screenshots, tool
// screenshots) as thumbnails. No
// loading="lazy": the virtualizer already mounts only the rows on screen,
// and native lazy loading never fired inside its transformed rows. The
// fixed thumbnail height keeps the row's height known before the bytes
// arrive: a row that grows on load pushed a ?seq= deep link's target off
// screen after the anchor had already scrolled to it.
function MessageImages({
  agent,
  sessionId,
  m,
  origin,
  onOpen,
}: {
  agent: string;
  sessionId: string;
  m: TranscriptMessage;
  origin?: "result" | "user";
  onOpen: (gallery: Gallery) => void;
}) {
  const items = m.images?.filter(
    (img) => !origin || Boolean(img.result) === (origin === "result"),
  );
  if (!items?.length) return null;
  const photos = items.map((img) => ({
    src: messageImageUrl(agent, sessionId, m.seq, img.index),
    alt: `Image ${img.index + 1} of message #${m.seq}`,
  }));

  return (
    <div className="mt-2 grid grid-cols-[repeat(auto-fill,minmax(min(100%,16rem),1fr))] gap-2">
      {items.map((img, index) => {
        const { src, alt } = photos[index];
        return (
          <button
            type="button"
            key={img.index}
            onClick={() => onOpen({ photos, index })}
            aria-haspopup="dialog"
            title={`Open image ${img.index + 1} (${img.mediaType})`}
            className="block max-w-full cursor-zoom-in overflow-hidden rounded border border-edge hover:border-edge-strong"
          >
            <img
              src={src}
              alt={alt}
              className="block h-36 sm:h-44 w-full object-contain"
            />
          </button>
        );
      })}
    </div>
  );
}

// Fetch the archived payload only when a call opens.
// Expansion state is owned by the transcript and passed in: this component
// mounts inside a virtualized row, so anything it held itself would be
// discarded the moment the row scrolled out of the window.
function MessageTools({
  agent,
  sessionId,
  tools,
  open,
  onToggle,
  result,
  selected,
  needle,
}: {
  agent: string;
  sessionId: string;
  tools: ToolCallRow[];
  open: ReadonlySet<number>;
  onToggle: (seq: number) => void;
  result: (seq: number, excerpt?: string) => ReactNode;
  selected?: number;
  needle: string;
}) {
  const [count, setCount] = useState(8);
  const shown = tools.filter(
    (t, i) =>
      i < count ||
      selected === t.seq ||
      open.has(t.seq) ||
      (needle &&
        [t.detail, t.name].some((v) => v?.toLowerCase().includes(needle))),
  );
  return (
    <div className="my-1">
      <div className="grid gap-1">
        {shown.map((t) => {
          // Read results, like diffs, are only fetched on expansion.
          const isCode = isCodeKind(t.kind);
          const failed = t.status === "error";
          const isOpen = open.has(t.seq);
          return (
            <div key={t.seq} data-call={t.seq} className="min-w-0 max-w-full">
              <button
                onClick={() => onToggle(t.seq)}
                aria-expanded={isOpen}
                title={t.detail}
                className="flex w-full items-baseline gap-2 rounded py-1.5 text-left font-mono text-data text-ink-faint hover:text-ink"
              >
                <span className="max-w-[45%] shrink-0 truncate">{t.name}</span>
                {t.detail && (
                  <span
                    className={
                      isOpen && !isCode
                        ? "text-left wrap-anywhere text-ink-dim"
                        : "truncate text-ink-dim"
                    }
                  >
                    {isCode
                      ? t.detail.split("\n")[0].slice(0, 80)
                      : shortPath(t.detail)}
                  </span>
                )}
                {failed && (
                  <span className="ml-auto shrink-0 text-warn">Failed</span>
                )}
                <span aria-hidden className="text-ink-faint">
                  {isOpen ? "▾" : "▸"}
                </span>
              </button>
              {isOpen && (
                <div className="grid gap-3 p-3 border-t border-edge">
                  <CallLinks agent={agent} sessionId={sessionId} call={t} />
                  <ToolExpansion
                    agent={agent}
                    sessionId={sessionId}
                    seq={t.seq}
                    showResult
                    inlinePath={isCode ? undefined : t.detail}
                    archived={(excerpt) => result(t.seq, excerpt)}
                  />
                </div>
              )}
            </div>
          );
        })}
        {shown.length < tools.length && (
          <button
            className="trace-link text-left text-meta"
            onClick={() => setCount(count + 8)}
          >
            More calls · {tools.length - shown.length} remaining
          </button>
        )}
      </div>
    </div>
  );
}
// Scrubber is the session minimap: one tick per bucket of messages,
// colored by who is speaking and whether the turn ran tools, with the
// on-screen slice marked. A long session is a document, and a document
// needs a sense of where you are in it and a way to reach the far end
// without dragging a scrollbar past a thousand cards.
//
// Ticks are bucketed rather than drawn one-per-message: a 10k-message
// session would otherwise put 10k nodes on screen to save the reader
// scrolling past 10k nodes.
function Scrubber({
  msgs,
  toolsByMsg,
  rangeStart,
  rangeEnd,
  onJump,
}: {
  msgs: TranscriptMessage[];
  toolsByMsg: Map<number, ToolCallRow[]>;
  rangeStart?: number;
  rangeEnd?: number;
  onJump: (index: number) => void;
}) {
  const buckets = useMemo(() => {
    if (msgs.length === 0) return [];
    const n = Math.min(SCRUB_BUCKETS, msgs.length);
    const size = msgs.length / n;
    return Array.from({ length: n }, (_, b) => {
      const from = Math.floor(b * size);
      const to = Math.max(from + 1, Math.floor((b + 1) * size));
      let user = 0;
      let tools = 0;
      for (let i = from; i < to && i < msgs.length; i++) {
        const m = msgs[i];
        if (isPrompt(m)) user++;
        if ((toolsByMsg.get(m.seq)?.length ?? 0) > 0) tools++;
      }
      return { from, to, user, tools };
    });
  }, [msgs, toolsByMsg]);

  // Below a couple of screens' worth of messages there is nothing to
  // navigate and the rail would be decoration.
  if (buckets.length < 24) return null;

  const last = msgs.length - 1;
  const position = !rangeStart
    ? 0
    : rangeEnd === last
      ? last
      : Math.floor((rangeStart + (rangeEnd ?? rangeStart)) / 2);
  return (
    <div className="flex items-center gap-3 px-1 font-mono text-micro text-ink-faint">
      <span>{fmtCount(msgs.length)} rows</span>
      <div className="relative flex h-5 min-w-0 flex-1 items-center gap-px focus-within:outline-2 focus-within:outline-accent">
        <PositionSlider
          style={{
            position: "absolute",
            inset: 0,
            width: "100%",
            height: "100%",
            opacity: 0,
          }}
          index={position}
          count={msgs.length}
          label="Transcript position"
          detail={`Message #${msgs[position]?.seq}`}
          title="Click or drag to jump through the displayed messages"
          onSeek={onJump}
        />
        {buckets.map((b, i) => {
          const inView =
            rangeStart !== undefined &&
            rangeEnd !== undefined &&
            b.to > rangeStart &&
            b.from <= rangeEnd;
          const color = inView
            ? "var(--color-accent)"
            : b.user
              ? "var(--color-ink)"
              : "var(--color-ink-faint)";
          return (
            <span
              key={i}
              aria-hidden
              style={{ background: color, opacity: inView ? 0.7 : 0.25 }}
              className={`pointer-events-none flex-1 transition-opacity ${inView ? "h-2" : b.tools ? "h-1.5" : "h-1"}`}
            />
          );
        })}
      </div>
      <span>#{msgs[position]?.seq}</span>
    </div>
  );
}

// computeDepths walks the agent-native entry tree (Claude parentUuid, Pi
// id/parentId): an entry's depth is parent depth + 1 when the parent is
// NOT the immediately preceding entry (a real branch), else parent depth —
// keeping the main thread flat while branches indent.
function computeDepths(msgs: TranscriptMessage[]): Map<number, number> {
  const bySeq = new Map<number, number>();
  const byExternal = new Map<string, TranscriptMessage>();
  for (const m of msgs) {
    if (m.externalId) byExternal.set(m.externalId, m);
  }
  let prev: TranscriptMessage | undefined;
  for (const m of msgs) {
    let depth = 0;
    const parent = m.parentId ? byExternal.get(m.parentId) : undefined;
    if (parent) {
      const parentDepth = bySeq.get(parent.seq) ?? 0;
      depth = prev && parent.seq !== prev.seq ? parentDepth + 1 : parentDepth;
    } else if (m.isSidechain) {
      depth = 1;
    }
    bySeq.set(m.seq, depth);
    prev = m;
  }
  return bySeq;
}
