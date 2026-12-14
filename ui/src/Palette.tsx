import { useEffect, useRef, useState } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { plural, type SearchHit } from "./api";
import { scopes, useArchiveSearch } from "./archiveSearch";
import { markSnippet, stripMarkers } from "./snippet";
import {
  dropEmpty,
  FilterBar,
  inputCls,
  selectCls,
  kindLabel,
  LoadError,
  useDebounced,
} from "./ui";
import { NAV } from "./nav";

interface Item {
  key: string;
  /** Plain label for pages and actions; hits render their snippet. */
  label?: string;
  hint?: string;
  hit?: SearchHit;
  run: () => void;
}

interface Group {
  heading: string;
  items: Item[];
}

// Mirrors the sidebar's order (see NAV in router.tsx): the jump list and
// the rail are two views of the same map, and disagreeing about the order
// makes the reader re-scan one of them.
// The palette has two modes, and jumping is the default one.
//
// "Jump" is what a palette is for: type two letters, hit enter, you are on
// the page. It is instant because it touches nothing but a local list.
// Search is a different act — it queries the whole corpus, it wants an
// agent filter, its results are passages rather than destinations — so it
// is an OPTION you step into rather than something that happens to every
// keystroke. Running both at once made every jump wait on a full-text
// query it never asked for.
type Mode = "jump" | "search";

export function Palette() {
  const [open, setOpen] = useState(false);
  const [mode, setMode] = useState<Mode>("jump");
  const [q, setQ] = useState("");
  const [agent, setAgent] = useState("");
  const [project, setProject] = useState("");
  const [kind, setKind] = useState("");
  const [cursor, setCursor] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLUListElement>(null);
  const navigate = useNavigate();
  const debouncedQ = useDebounced(q.trim(), 200);
  const debouncedProject = useDebounced(project, 200);

  const enterSearch = () => {
    setMode("search");
    setCursor(0);
    inputRef.current?.focus();
  };
  const leaveSearch = () => {
    setMode("jump");
    setCursor(0);
    inputRef.current?.focus();
  };
  const close = () => {
    setOpen(false);
    setMode("jump");
  };
  // ⌘K toggles, so the handler has to know whether the palette is up. It
  // re-registers on `open` and reads it straight from the render — the same
  // shape as the Escape listener below. Registering once and routing `open`
  // through a ref was a second copy of the state to keep in step.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey) || e.key.toLowerCase() !== "k") return;
      e.preventDefault();
      // Closing goes through close(), like every other way out. Toggling
      // `open` alone left the mode behind, so the next ⌘K reopened into
      // whatever search the last visit had ended in — the palette is a
      // jump list first, and it has to open as one every time.
      if (open) close();
      else {
        setOpen(true);
        setCursor(0);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
    // close() only sets state.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  // The other way in — openPalette() from anywhere — reads no state, so it
  // registers once.
  useEffect(() => {
    // An explicit query (the /search doorway, a v1 bookmark) opens straight
    // into search — that request is unambiguous.
    const openPalette = (e: WindowEventMap["ccpeek-palette"]) => {
      const initial = e.detail?.q;
      if (initial) {
        setQ(initial);
        setMode("search");
      }
      setOpen(true);
      setCursor(0);
    };
    window.addEventListener("ccpeek-palette", openPalette);
    return () => window.removeEventListener("ccpeek-palette", openPalette);
  }, []);

  useEffect(() => {
    if (open) inputRef.current?.select();
  }, [open]);

  // Escape steps back one level before it closes: out of search first,
  // then out of the palette. It listens on the window rather than the
  // input because clicking a row moves focus off the box, and escape has
  // to keep working from there.
  useEffect(() => {
    if (!open) return undefined;
    const onEsc = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.preventDefault();
      if (mode === "search") leaveSearch();
      else close();
    };
    window.addEventListener("keydown", onEsc);
    return () => window.removeEventListener("keydown", onEsc);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, mode]);

  const searching = mode === "search" && q.trim().length >= 2;
  // Don't let Enter open a result for the previous input during the debounce.
  const settling = q.trim() !== debouncedQ || project !== debouncedProject;
  const results = useArchiveSearch(
    open && searching && !settling ? debouncedQ : "",
    agent,
    debouncedProject,
    kind,
  );
  const findFilters = dropEmpty({}, { q: q.trim(), agent, project, kind });

  if (!open) return null;

  const groups: Group[] = [];

  if (mode === "jump") {
    const pages: Item[] = NAV.filter((p) =>
      p.label.toLowerCase().includes(q.toLowerCase()),
    ).map((p) => ({
      key: `page:${p.to}`,
      label: p.label,
      run: () => {
        close();
        void navigate({ to: p.to });
      },
    }));
    if (pages.length > 0) groups.push({ heading: "Jump to", items: pages });
    // Search is an ACTION in the list, so it is discoverable without
    // knowing a shortcut and reachable with the same enter key as
    // everything else. It carries whatever has been typed, so "rate" +
    // enter on this row starts that search rather than discarding it.
    groups.push({
      heading: "Actions",
      items: [
        {
          key: "action:search",
          label: q.trim()
            ? `Search history for “${q.trim()}”`
            : "Search messages, commands, files and artifacts…",
          hint: "→",
          run: enterSearch,
        },
      ],
    });
  } else {
    const matches: Item[] = results.hits.slice(0, 30).map((h, i) => ({
      key: `hit:${i}`,
      hit: h,
      run: () => {
        close();
        if (h.sessionId) {
          void navigate({
            to: "/sessions/$agent/$sessionId",
            params: { agent: h.agent, sessionId: h.sessionId },
            search:
              h.toolSeq != null
                ? { tab: "trace", call: h.toolSeq }
                : { seq: h.seq },
          });
        } else if (h.artifact) {
          void navigate({
            to: "/artifacts/$agent/$kind/$name",
            params: { agent: h.agent, kind: h.docType, name: h.artifact },
          });
        }
      },
    }));
    if (matches.length > 0) groups.push({ heading: "Matches", items: matches });
  }

  const items = groups.flatMap((g) => g.items);
  // Where each group starts in the flattened list, so a row can state its
  // position without a counter mutated as the list renders.
  const offsets = groups.map((_, gi) =>
    groups.slice(0, gi).reduce((n, g) => n + g.items.length, 0),
  );
  const clamped = Math.min(cursor, Math.max(items.length - 1, 0));

  const move = (delta: number) => {
    const next = Math.max(0, Math.min(clamped + delta, items.length - 1));
    setCursor(next);
    listRef.current
      ?.querySelector(`[data-idx="${next}"]`)
      ?.scrollIntoView({ block: "nearest" });
  };

  return (
    <div className="fixed inset-0 z-50 bg-black/50 p-4 pt-20" onClick={close}>
      <div
        role="dialog"
        aria-modal="true"
        aria-label="Command palette"
        className="mx-auto flex max-h-[80vh] max-w-2xl flex-col overflow-hidden rounded-md border border-edge bg-surface-1 shadow-xl"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center gap-2 border-b border-edge pr-3">
          {/* The mode is on screen, not remembered: a palette that behaves
              differently with no visible reason is a palette you stop
              trusting. */}
          {mode === "search" && (
            <button
              type="button"
              onClick={leaveSearch}
              title="Back to jump (esc)"
              className="ml-3 shrink-0 rounded bg-surface-2 px-1.5 py-0.5 font-mono text-micro text-accent"
            >
              search ✕
            </button>
          )}
          <input
            ref={inputRef}
            value={q}
            onChange={(e) => {
              setQ(e.target.value);
              setCursor(0);
            }}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown") {
                e.preventDefault();
                move(1);
              }
              if (e.key === "ArrowUp") {
                e.preventDefault();
                move(-1);
              }
              if (e.key === "Enter") {
                if (searching && (e.metaKey || e.ctrlKey)) {
                  close();
                  void navigate({ to: "/find", search: findFilters });
                } else items[clamped]?.run();
              }
              // Backspace on an empty search box leaves the mode, the way
              // a removable filter chip behaves everywhere else.
              if (e.key === "Backspace" && mode === "search" && q === "") {
                leaveSearch();
              }
            }}
            placeholder={
              mode === "search"
                ? "Search messages, commands, paths and artifacts…"
                : "Jump to a page…"
            }
            aria-label={mode === "search" ? "Search query" : "Jump to a page"}
            className={`min-w-0 flex-1 bg-transparent py-3 text-sm outline-hidden! placeholder:text-ink-faint ${
              mode === "search" ? "px-2" : "px-4"
            }`}
          />
        </div>
        {mode === "search" && (
          <div className="border-b border-edge px-3 py-2">
            <FilterBar
              agent={agent}
              onAgent={(value) => {
                setAgent(value);
                setCursor(0);
              }}
            >
              <select
                aria-label="Search in"
                className={selectCls}
                value={kind}
                onChange={(e) => {
                  setKind(e.target.value);
                  setCursor(0);
                }}
              >
                {scopes.map(([k, label]) => (
                  <option key={k} value={k}>
                    {label}
                  </option>
                ))}
              </select>
              <input
                type="search"
                aria-label="Project path"
                className={`min-w-0 flex-1 basis-36 ${inputCls}`}
                placeholder="Project path…"
                value={project}
                onChange={(e) => {
                  setProject(e.target.value);
                  setCursor(0);
                }}
              />
            </FilterBar>
          </div>
        )}

        <ul ref={listRef} className="min-h-0 flex-1 overflow-y-auto py-1">
          {groups.map((g, gi) => (
            <li key={g.heading}>
              <div className="microlabel px-4 pt-2 pb-1">{g.heading}</div>
              <ul>
                {g.items.map((item, gIdx) => {
                  const i = offsets[gi] + gIdx;
                  return (
                    <li key={item.key}>
                      <button
                        type="button"
                        data-idx={i}
                        onClick={item.run}
                        onMouseEnter={() => setCursor(i)}
                        className={`flex w-full items-baseline gap-2 px-4 py-2 text-left ${
                          i === clamped ? "bg-surface-2" : ""
                        }`}
                      >
                        {item.hit ? (
                          <HitRow hit={item.hit} />
                        ) : (
                          <>
                            <span className="min-w-0 flex-1 truncate text-sm">
                              {item.label}
                            </span>
                            {item.hint && (
                              <span className="shrink-0 font-mono text-meta text-ink-faint">
                                {item.hint}
                              </span>
                            )}
                          </>
                        )}
                      </button>
                    </li>
                  );
                })}
              </ul>
            </li>
          ))}
          {/* The verdict is about the query that actually RAN. Reading the
              immediate box while the query waited on its debounce flashed
              "No matches for X" for 200ms before the search had been made —
              a wrong answer, and the one the eye lands on. */}
          {mode === "search" && results.error != null && (
            <li className="px-4 py-3">
              <LoadError error={results.error} compact />
            </li>
          )}
          {mode === "search" && results.error == null && items.length === 0 && (
            <li className="px-4 py-3 text-sm text-ink-dim">
              {q.trim().length < 2
                ? "Keep typing — search needs two characters."
                : settling || results.isFetching
                  ? "Searching…"
                  : `No matches for “${debouncedQ.trim()}”.`}
            </li>
          )}
        </ul>

        <div className="flex flex-wrap items-center gap-3 border-t border-edge px-4 py-2 font-mono text-micro text-ink-faint">
          <span className="max-sm:hidden">↑↓ move</span>
          <span className="max-sm:hidden">
            ↵ {mode === "search" ? "open" : "go"}
          </span>
          <span>esc {mode === "search" ? "back" : "close"}</span>
          {searching && (
            <>
              <span className="ml-auto tabular-nums">
                {settling || results.isFetching
                  ? "searching…"
                  : results.error
                    ? null
                    : `${items.length < results.count ? items.length + " of " : ""}${plural(results.count, "match", "matches")}`}
              </span>
              <Link
                className="trace-link"
                to="/find"
                search={findFilters}
                onClick={close}
                title="Open Find (⌘/Ctrl + Enter)"
              >
                View all results
              </Link>
            </>
          )}
        </div>
      </div>
    </div>
  );
}

// HitRow shows what matched and where, with the FTS match marked — the
// palette used to render a stripped 70-character prefix, which for a code
// corpus was usually the part before anything interesting.
function HitRow({ hit }: { hit: SearchHit }) {
  return (
    <div className="min-w-0 flex-1">
      <div className="mb-0.5 flex min-w-0 items-baseline gap-2 font-mono text-micro text-ink-faint">
        <span className="shrink-0 text-accent">{hit.agent}</span>
        <span className="shrink-0">{kindLabel(hit.docType)}</span>
        {hit.title && <span className="min-w-0 truncate">{hit.title}</span>}
        <span className="ml-auto shrink-0">
          {hit.toolSeq != null
            ? "Trace ↗"
            : hit.sessionId
              ? "session"
              : "artifact"}
        </span>
      </div>
      <p
        className="line-clamp-2 wrap-anywhere text-sm [&>mark]:rounded [&>mark]:bg-accent/30 [&>mark]:px-0.5 [&>mark]:text-ink"
        // markSnippet escapes the snippet before turning the FTS
        // delimiters into <mark>; stripMarkers is the plain-text fallback.
        dangerouslySetInnerHTML={{ __html: markSnippet(hit.snippet) }}
        title={stripMarkers(hit.snippet)}
      />
    </div>
  );
}
