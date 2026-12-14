import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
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
  onDisclosureKey,
  PALETTE_KEY,
  Segmented,
  SkeletonRows,
  openPalette,
  toolColor,
  useDebounced,
  useSlashFocus,
  useToggleSet,
} from "../../ui";
import { CallLinks } from "./Trace";
import { isCodeKind, ToolExpansion } from "./ToolExpansion";

// Transcript lenses: the reader's filter over a session that can run to
// thousands of entries.
type Lens = "all" | "talk" | "prompts" | "tools";

// Claude also records tool results as user messages with no prompt text.
function isPrompt(m: TranscriptMessage) {
  return (
    m.role === "user" &&
    m.kind === "message" &&
    (m.text.trim() !== "" || (m.images?.length ?? 0) > 0)
  );
}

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
  const [image, setImage] = useState<{ src: string; alt: string } | null>(null);
  const lightbox = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    if (image) lightbox.current?.showModal();
  }, [image]);
  const [treeView, setTreeView] = useState(false);
  const [lens, setLens] = useState<Lens>("all");
  const [find, setFind] = useState("");
  const [copiedSeq, setCopiedSeq] = useState<number | null>(null);
  const findBox = useRef<HTMLInputElement>(null);
  useSlashFocus(findBox);
  // Meta entries (toolResult, system, …) render as one-line excerpts;
  // clicking reveals the full stored text.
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
      kinds: Map<string, number>;
      failed: number;
      changes: ToolCallRow[];
    }[] = [];
    for (const m of msgs) {
      if (isPrompt(m)) {
        turns.push({
          seq: m.seq,
          text: m.text.trim() || "(no text)",
          createdAt: m.createdAt,
          calls: 0,
          kinds: new Map(),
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
          turn.kinds.set(c.kind, (turn.kinds.get(c.kind) ?? 0) + 1);
        }
      }
    }
    return newestFirst ? turns.toReversed() : turns;
  }, [msgs, toolsByMsg, newestFirst]);

  // Tool-only messages carry no prose: fold them into their tool chips
  // and drop rows that have neither text nor tools (unless deep-linked).
  // Memoized like its two neighbours above: it runs over the whole loaded
  // transcript, it feeds the virtualizer's count and key function, and its
  // identity is a dependency of two effects — so an unmemoized rebuild
  // costs a pass over every loaded message on every scroll frame.
  const withContent = useMemo(
    () =>
      msgs.filter(
        (m) =>
          m.text.trim() !== "" ||
          Boolean(m.thinking) ||
          (m.images?.length ?? 0) > 0 ||
          (toolsByMsg.get(m.seq)?.length ?? 0) > 0 ||
          m.seq === focusSeq,
      ),
    [msgs, toolsByMsg, focusSeq],
  );
  // On top of that the reader picks a lens. A thousand-message session is
  // a document, and "show me only what I asked for" or "only what it ran"
  // is how you navigate one — scrolling was previously the only tool.
  // Debounced like every sibling filter (Commands, Sessions, Compare, the
  // palette): a thousand-message session is megabytes of text, and an
  // undebounced needle re-scanned all of it — and re-rendered the windowed
  // list — on every keystroke.
  const needle = useDebounced(find.trim().toLowerCase(), 200);
  // Lowercased ONCE per loaded page rather than once per keystroke.
  const haystack = useMemo(
    () => new Map(withContent.map((m) => [m.seq, m.text.toLowerCase()])),
    [withContent],
  );
  const visible = useMemo(() => {
    const filtered = withContent.filter((m) => {
      if (m.seq === focusSeq) return true;
      const isUser = isPrompt(m);
      const isAssistant = m.role === "assistant";
      const hasTools = (toolsByMsg.get(m.seq)?.length ?? 0) > 0;
      if (lens === "prompts" && !isUser) return false;
      if (lens === "tools" && !hasTools) return false;
      if (lens === "talk" && !isUser && !isAssistant) return false;
      if (needle && !haystack.get(m.seq)?.includes(needle)) return false;
      return true;
    });
    return newestFirst ? filtered.toReversed() : filtered;
  }, [withContent, haystack, toolsByMsg, focusSeq, lens, needle, newestFirst]);
  const hidden = msgs.length - withContent.length;
  const filteredOut = withContent.length - visible.length;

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
    msgs,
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
    if (focusSeq === undefined || focusDone || !chipsSettled) return;
    const idx = visible.findIndex((m) => m.seq === focusSeq);
    if (idx < 0) return;
    quietSpy();
    const row = document.getElementById(`seq-${focusSeq}`);
    if (row) {
      // Align the mounted row before paint, then release the gate in the
      // same layout commit. A delayed retry loop can steal the reader's
      // first scroll after the target appears.
      row.scrollIntoView({ block: "center", behavior: "instant" });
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
    chipsSettled,
    visible,
    virtualizer,
    virtualItems[0]?.key,
    virtualItems[virtualItems.length - 1]?.key,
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
          {hidden > 0 && ` · ${fmtCount(hidden)} empty folded`}
          {filteredOut > 0 && ` · ${fmtCount(filteredOut)} filtered out`}
        </span>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          {chipsSettled && failures.length > 0 && (
            <button
              type="button"
              className="rounded border border-warn/40 bg-warn/5 px-2 py-1 font-mono text-xs text-warn"
              aria-label="Next failed call"
              onClick={() =>
                revealCall(
                  failures[
                    (failures.findIndex((t) => t.seq === lastFailure) + 1) %
                      failures.length
                  ],
                )
              }
            >
              {failures.length} failed · Next ↗
            </button>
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
            className="rounded border border-edge bg-surface px-2 py-1.5 font-mono text-xs"
          >
            <option value="oldest">Oldest first</option>
            <option value="newest">Newest first</option>
          </select>
          {prompts.length > 0 && (
            <select
              aria-label="Jump to prompt"
              value=""
              className="max-w-48 rounded border border-edge bg-surface px-2 py-1.5 font-mono text-xs"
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
          <input
            ref={findBox}
            value={find}
            onChange={(e) => setFind(e.target.value)}
            placeholder="Find in transcript…"
            aria-label="Find in loaded transcript"
            title="Press / to focus"
            className="w-44 rounded-md border border-edge bg-surface-1 px-2 py-1 font-mono text-xs placeholder:text-ink-faint"
          />
          <Segmented
            label="Transcript lens"
            value={lens}
            onChange={setLens}
            options={[
              { value: "all", label: "all" },
              { value: "talk", label: "talk" },
              { value: "prompts", label: "prompts" },
              { value: "tools", label: "tools" },
            ]}
          />
          <button
            type="button"
            onClick={() => setTreeView((v) => !v)}
            aria-pressed={treeView}
            className={`rounded-md border border-edge px-2 py-1.5 font-mono text-xs transition-colors hover:border-edge-strong ${
              treeView ? "bg-surface-2 text-ink" : "text-ink-dim hover:text-ink"
            }`}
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
            className="rounded-md border border-edge px-3 py-1.5 font-mono text-xs text-ink-dim hover:text-ink disabled:opacity-50"
          >
            {loadingAbove
              ? "Loading…"
              : newestFirst
                ? "Load newer"
                : "Load older"}
          </button>
        </div>
      )}
      {/* The rail is a sibling in a flex row, not an overlay: it reserves
          its own column so it can never sit on top of the transcript. */}
      <div className="flex gap-3">
        {prompts.length > 0 && (
          <nav
            aria-label="Loaded prompts"
            className="sticky top-16 hidden max-h-[80dvh] w-72 shrink-0 self-start divide-y divide-edge overflow-auto rounded-card border border-edge bg-surface-1 xl:block"
          >
            <h2 className="microlabel p-3">
              Prompts · {prompts.length} loaded
            </h2>
            {prompts.slice(startPrompt, startPrompt + 8).map((m) => (
              <button
                type="button"
                className="trace-row"
                key={m.seq}
                aria-pressed={prompts[activeIndex] === m}
                onClick={() => jumpPrompt(m.seq)}
              >
                <span className="mb-1 flex items-center gap-2 font-mono text-xs text-ink-faint">
                  <span className="text-assistant">#{m.seq}</span>
                  {localClock(m.createdAt)}
                  {chipsSettled && m.calls > 0 && (
                    <span className="ml-auto">{plural(m.calls, "tool")}</span>
                  )}
                </span>
                <span className="line-clamp-2 wrap-anywhere">
                  {m.text.slice(0, 160)}
                </span>
                {chipsSettled && m.calls > 0 && (
                  <span className="mt-1 flex flex-wrap gap-2 font-mono text-xs">
                    {Array.from(m.kinds, ([kind, n]) => (
                      <span key={kind} style={{ color: toolColor(kind) }}>
                        {n} {kind.replace(/^file_/, "").replaceAll("_", " ")}
                      </span>
                    ))}
                  </span>
                )}
                {chipsSettled && m.failed > 0 && (
                  <span className="mt-1 block font-mono text-xs text-warn">
                    {m.failed} failed
                  </span>
                )}
              </button>
            ))}
            {chipsSettled && activePrompt?.changes.length > 0 && (
              <div className="p-3 space-y-2 border-t border-edge">
                <h3 className="microlabel">In this turn</h3>
                {activePrompt.changes.map((t) => (
                  <button
                    type="button"
                    key={t.seq}
                    onClick={() => revealCall(t)}
                    className={`block w-full truncate text-left font-mono text-meta hover:underline ${t.status === "error" ? "text-warn" : "text-accent"}`}
                  >
                    {t.status === "error" ? "Failed" : "Change"} ·{" "}
                    {t.detail || t.name} ↗
                  </button>
                ))}
              </div>
            )}
          </nav>
        )}
        <ol
          ref={listRef}
          className="relative min-w-0 flex-1"
          style={{ height: virtualizer.getTotalSize() }}
        >
          {virtualItems.map((vi) => {
            const m = visible[vi.index];
            const msgTools = toolsByMsg.get(m.seq) ?? [];
            const isUser = isPrompt(m);
            const isAssistant = m.role === "assistant";
            const isMeta = !isUser && !isAssistant;
            const glyph = isUser ? "You" : isAssistant ? agent : m.role;
            return (
              <li
                key={vi.key}
                id={`seq-${m.seq}`}
                data-index={vi.index}
                ref={virtualizer.measureElement}
                className="absolute top-0 left-0 w-full pb-1"
                style={{
                  transform: `translateY(${vi.start - virtualizer.options.scrollMargin}px)`,
                }}
              >
                <div
                  style={
                    treeView
                      ? {
                          marginLeft: `${Math.min(depths.get(m.seq) ?? 0, 12) * 16}px`,
                        }
                      : undefined
                  }
                  className={`border-l-2 px-3 sm:px-5 ${m.seq === focusSeq ? "border-accent bg-accent/5" : isUser ? "border-assistant bg-assistant/5" : "border-transparent"} ${isMeta ? "py-1" : "py-2.5"} ${m.isSidechain ? "border-dashed" : ""} ${m.isSidechain && !treeView ? "ml-8" : ""}`}
                >
                  {/* An expandable meta line is a disclosure control, so it
                      carries the semantics of one: reachable by tab, opened
                      with enter or space, and announced as expanded or
                      collapsed. It was a mouse-only <div>. */}
                  <div
                    {...(isMeta && m.text.trim() !== ""
                      ? {
                          role: "button",
                          tabIndex: 0,
                          "aria-expanded": openMeta.has(m.seq),
                          onClick: () => toggleMeta(m.seq),
                          onKeyDown: (e: ReactKeyboardEvent<HTMLElement>) =>
                            onDisclosureKey(e, () => toggleMeta(m.seq)),
                        }
                      : {})}
                    className={`flex min-w-0 gap-2 font-mono text-meta text-ink-faint ${isMeta ? "" : "mb-1"} ${
                      isMeta && m.text.trim() !== ""
                        ? "cursor-pointer hover:text-ink-dim"
                        : ""
                    }`}
                  >
                    {/* Identity and coordinates sit TOGETHER at the head of
                      the message. The seq and timestamp used to be flung
                      to the far right edge — 1200px from the role they
                      belong to, so reading "who said this, and when" meant
                      crossing the full width of the screen and back. */}
                    <span
                      className={`shrink-0 ${
                        isAssistant
                          ? "text-accent"
                          : isUser
                            ? "font-medium text-assistant"
                            : ""
                      }`}
                    >
                      {m.isSidechain ? "↳ " : ""}
                      {glyph}
                      {m.kind !== "message" ? ` · ${m.kind}` : ""}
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
                      <span
                        title={fullWhen(m.createdAt)}
                        className="shrink-0 tabular-nums"
                      >
                        {localClock(m.createdAt)}
                      </span>
                    )}
                    {isMeta && m.text.trim() !== "" && (
                      <>
                        <span className="shrink-0 text-accent">
                          {openMeta.has(m.seq) ? "▾" : "▸"}
                        </span>
                        {!openMeta.has(m.seq) && (
                          <span className="min-w-0 truncate text-ink-faint italic">
                            {m.text.slice(0, 120)}
                          </span>
                        )}
                      </>
                    )}
                    {m.model && (
                      <span
                        title={m.model}
                        className="ml-auto min-w-0 truncate"
                      >
                        {m.model}
                      </span>
                    )}
                  </div>
                  {isMeta && openMeta.has(m.seq) && (
                    <pre className="mt-1.5 max-h-96 overflow-auto rounded-md border border-edge bg-surface px-3 py-2 font-mono text-meta leading-relaxed whitespace-pre-wrap">
                      {m.text}
                    </pre>
                  )}
                  {m.thinking && (
                    <Thinking
                      text={m.thinking}
                      open={openThinking.has(m.seq)}
                      onToggle={() => toggleThinking(m.seq)}
                    />
                  )}
                  {!isMeta &&
                    m.text.trim() !== "" &&
                    (m.html ? (
                      <div
                        className="prose-msg measure"
                        dangerouslySetInnerHTML={{ __html: m.html }}
                      />
                    ) : (
                      <div className="measure text-sm leading-relaxed whitespace-pre-wrap">
                        {m.text}
                      </div>
                    ))}
                  {(m.images?.length ?? 0) > 0 && (
                    <MessageImages
                      agent={agent}
                      sessionId={sessionId}
                      m={m}
                      onOpen={setImage}
                    />
                  )}
                  {msgTools.length > 0 && (
                    <MessageTools
                      agent={agent}
                      sessionId={sessionId}
                      tools={msgTools}
                      open={openTools}
                      onToggle={toggleTool}
                      className={m.text.trim() !== "" ? "mt-2" : ""}
                    />
                  )}
                </div>
              </li>
            );
          })}
        </ol>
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
            className="rounded-md border border-edge px-3 py-1.5 font-mono text-xs text-ink-dim hover:text-ink disabled:opacity-50"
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
      {image && (
        <dialog
          ref={lightbox}
          aria-label={image.alt}
          className="m-auto max-h-[95dvh] max-w-[95vw] rounded-card border border-edge bg-surface-1 text-ink shadow-xl backdrop:bg-black/80"
          onKeyDown={(event) => event.stopPropagation()}
          onClose={() => setImage(null)}
          onClick={(event) => {
            if (event.target === event.currentTarget)
              event.currentTarget.close();
          }}
        >
          <div className="flex items-center gap-3 p-3 text-xs">
            <span className="trace-meta mr-auto">{image.alt}</span>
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
              className="rounded border border-edge px-3 py-1 hover:bg-surface-2"
              onClick={() => lightbox.current?.close()}
            >
              Close
            </button>
          </div>
          <img
            className="mx-auto max-h-[80dvh] max-w-full object-contain"
            src={image.src}
            alt={image.alt}
          />
        </dialog>
      )}
    </div>
  );
}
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
        <span className="shrink-0 text-assistant/70">
          {open ? "▾" : "▸"} thinking
        </span>
        {!open && (
          <span className="min-w-0 truncate italic">{text.split("\n")[0]}</span>
        )}
      </button>
      {open && (
        <div className="measure mt-1 border-l-2 border-assistant/30 pl-3 text-sm leading-relaxed whitespace-pre-wrap text-ink-dim italic">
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
  onOpen,
}: {
  agent: string;
  sessionId: string;
  m: TranscriptMessage;
  onOpen: (image: { src: string; alt: string }) => void;
}) {
  return (
    <div className="mt-2 flex flex-wrap gap-2">
      {m.images?.map((img) => {
        const src = messageImageUrl(agent, sessionId, m.seq, img.index);
        const alt = `Image ${img.index + 1} of message #${m.seq}`;
        return (
          <button
            type="button"
            key={img.index}
            onClick={() => onOpen({ src, alt })}
            aria-haspopup="dialog"
            title={`Open image ${img.index + 1} (${img.mediaType})`}
            className="block max-w-full cursor-zoom-in overflow-hidden rounded border border-edge hover:border-edge-strong"
          >
            <img
              src={src}
              alt={alt}
              className="block h-48 w-auto max-w-full object-contain sm:max-w-xs"
            />
          </button>
        );
      })}
    </div>
  );
}

// MessageTools renders a message's tool calls as kind-colored chips;
// expandable chips fetch their full payload (diff excerpts, complete
// command) only when opened — chip rows never carry them.
//
// Expansion state is owned by the transcript and passed in: this component
// mounts inside a virtualized row, so anything it held itself would be
// discarded the moment the row scrolled out of the window.
function MessageTools({
  agent,
  sessionId,
  tools,
  open,
  onToggle,
  className = "",
}: {
  agent: string;
  sessionId: string;
  tools: ToolCallRow[];
  open: ReadonlySet<number>;
  onToggle: (seq: number) => void;
  className?: string;
}) {
  return (
    <div className={className}>
      <div className="grid gap-1">
        {tools.map((t) => {
          // Read results, like diffs, are only fetched on expansion.
          const isCode = isCodeKind(t.kind);
          const failed = t.status === "error";
          const expandable =
            failed ||
            t.kind === "file_read" ||
            t.kind === "file_edit" ||
            t.kind === "file_write" ||
            (isCode && Boolean(t.detail)) ||
            Boolean(t.detail && t.detail.length > 80);
          const isOpen = open.has(t.seq);
          return (
            <div
              key={t.seq}
              className={`min-w-0 max-w-full rounded-control border ${failed ? "border-warn/40 bg-warn/5" : isOpen ? "border-edge bg-surface-1" : "border-transparent"}`}
            >
              <button
                onClick={expandable ? () => onToggle(t.seq) : undefined}
                aria-expanded={expandable ? isOpen : undefined}
                title={t.detail}
                className={`flex w-full items-baseline gap-2 rounded px-2 py-1.5 text-left font-mono text-data ${expandable ? "cursor-pointer hover:bg-surface-2" : "cursor-default"}`}
              >
                <span
                  aria-hidden
                  className="inline-block h-1.5 w-1.5 shrink-0 self-center rounded-full"
                  style={{ background: toolColor(t.kind) }}
                />
                <span style={{ color: toolColor(t.kind) }}>{t.name}</span>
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
                {expandable && (
                  <span className="text-ink-faint">{isOpen ? "▾" : "▸"}</span>
                )}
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
                  />
                </div>
              )}
            </div>
          );
        })}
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
    <div className="hidden w-6 shrink-0 xl:block">
      <div className="sticky top-16 flex h-[70vh] flex-col rounded border border-edge bg-surface-1 px-1 focus-within:outline-2 focus-within:outline-accent hover:border-edge-strong">
        <input
          type="range"
          min={0}
          max={last}
          value={position}
          aria-label="Transcript position"
          aria-orientation="vertical"
          aria-valuetext={`Message #${msgs[position]?.seq}, ${position + 1} of ${msgs.length} shown`}
          title="Click or drag to jump through the displayed messages"
          onChange={(e) => onJump(e.currentTarget.valueAsNumber)}
          className="absolute inset-0 h-full w-full cursor-pointer opacity-0 [writing-mode:vertical-lr]"
        />
        {buckets.map((b, i) => {
          const inView =
            rangeStart !== undefined &&
            rangeEnd !== undefined &&
            b.to > rangeStart &&
            b.from <= rangeEnd;
          const color = b.user
            ? "var(--color-assistant)"
            : b.tools
              ? "var(--color-tool-shell)"
              : "var(--color-accent)";
          return (
            <span
              key={i}
              aria-hidden
              style={{ background: color, opacity: inView ? 1 : 0.22 }}
              className="pointer-events-none w-full flex-1 transition-opacity"
            />
          );
        })}
      </div>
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
