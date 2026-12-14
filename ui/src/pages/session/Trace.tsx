import { useEffect, useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import type { ToolCallRow } from "../../api";
import { localClock } from "../../time";
import { EmptyNote, TimeAxis, kindLabel, toolColor } from "../../ui";
import { JumpButton, ToolExpansion } from "./ToolExpansion";

// Some adapters omit timestamps. Use call order so a
// missing clock never moves an event to the beginning of a session.
function tracks(tools: ToolCallRow[], turns?: ToolCallRow[]) {
  const lanes = new Map<string, number[]>();
  // On a call-order axis, mark the first call after each prompt.
  if (turns) {
    const starts: number[] = [];
    let next = 0;
    for (const turn of turns) {
      if (turn.kind !== "prompt") continue;
      while (next < tools.length && tools[next].messageSeq < turn.messageSeq)
        next++;
      if (next < tools.length && starts.at(-1) !== next) starts.push(next);
    }
    if (starts.length) lanes.set("prompt", starts);
  }
  tools.forEach(({ kind, status }, i) => {
    const lane = lanes.get(kind) ?? [];
    lane.push(i);
    lanes.set(kind, lane);
    if (status === "error") {
      const failures = lanes.get("failures") ?? [];
      failures.push(i);
      lanes.set("failures", failures);
    }
  });
  // One SVG path per kind keeps long sessions out of the DOM.
  return Array.from(lanes, ([kind, positions]) => ({
    kind,
    positions,
    path: positions.map((i) => `M${i + 0.5} 0.15v0.7`).join(""),
  }));
}

// Pointer presses seek within a track. A keyboard press has no pointer
// position, so it advances to the next event of that kind and wraps.
function trackTarget(
  positions: number[],
  index: number,
  count: number,
  button: HTMLButtonElement,
  clientX: number | null,
) {
  if (clientX === null) return positions.find((i) => i > index) ?? positions[0];
  const { left, width } = button.getBoundingClientRect();
  const target = ((clientX - left) / width) * count - 0.5;
  return positions.reduce((best, i) =>
    Math.abs(i - target) < Math.abs(best - target) ? i : best,
  );
}

const isTurn = (t: ToolCallRow) => t.kind === "prompt" || t.kind === "reply";
const isEdit = (t: ToolCallRow) =>
  t.kind === "file_edit" || t.kind === "file_write";

export function CallLinks({
  agent,
  sessionId,
  call,
  tab,
}: {
  agent: string;
  sessionId: string;
  call: ToolCallRow;
  tab?: string;
}) {
  return (
    <span className="flex flex-wrap gap-3 text-xs">
      {(["trace", "replay", "files"] as const).map((target) =>
        target === tab || (target === "files" && !isEdit(call)) ? null : (
          <Link
            key={target}
            className="trace-link"
            to="/sessions/$agent/$sessionId"
            params={{ agent, sessionId }}
            search={{ tab: target, call: call.seq }}
          >
            Open in{" "}
            {target === "trace"
              ? "Trace"
              : target === "files"
                ? "Files"
                : "Replay"}
          </Link>
        ),
      )}
    </span>
  );
}

export function Trace({
  tools,
  replay = false,
  turns,
  history,
  allCalls,
  initialCall,
  agent,
  sessionId,
  onJump,
}: {
  tools: ToolCallRow[];
  replay?: boolean;
  turns?: ToolCallRow[];
  history?: boolean;
  allCalls?: ToolCallRow[];
  initialCall?: number;
  agent: string;
  sessionId: string;
  onJump: (seq: number) => void;
}) {
  const lanes = useMemo(() => tracks(tools, turns), [tools, turns]);
  const [cursor, setCursor] = useState(() =>
    initialCall === undefined
      ? 0
      : Math.max(
          0,
          tools.findIndex((t) => !isTurn(t) && t.seq === initialCall),
        ),
  );
  const index = Math.min(cursor, tools.length - 1);
  const [speed, setSpeed] = useState(1);
  const [playing, setPlaying] = useState(false);
  const [showTracks, setShowTracks] = useState(!replay);
  const last = index === tools.length - 1;
  useEffect(() => {
    if (!playing || last) return undefined;
    const id = window.setTimeout(() => {
      setCursor(index + 1);
      if (index + 2 >= tools.length) setPlaying(false);
    }, 1500 / speed);
    return () => window.clearTimeout(id);
  }, [playing, index, last, tools.length, speed]);
  function select(i: number) {
    setPlaying(false);
    setCursor(i);
  }
  useEffect(() => {
    if (!replay || tools.length < 2) return undefined;
    function key(e: KeyboardEvent) {
      if (
        e.defaultPrevented ||
        e.metaKey ||
        e.ctrlKey ||
        e.altKey ||
        !(e.target instanceof HTMLElement) ||
        e.target.closest(
          "dialog,input,textarea,select,[contenteditable=true],[role=dialog]",
        )
      )
        return;
      switch (e.key) {
        case " ":
          if (e.target.closest("button,a")) return;
          if (last) setCursor(0);
          setPlaying((p) => !p);
          break;
        case "ArrowRight":
        case "]":
          select(Math.min(index + 1, tools.length - 1));
          break;
        case "ArrowLeft":
        case "[":
          select(Math.max(index - 1, 0));
          break;
        case "0":
          select(0);
          break;
        case "+":
          setSpeed((s) => (s === 4 ? 1 : s * 2));
          break;
        default:
          return;
      }
      e.preventDefault();
    }
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [replay, index, last, tools.length]);
  const current = tools[index];
  if (!current)
    return (
      <EmptyNote>
        {replay ? "No recorded turns or calls." : "No tool calls recorded."}
      </EmptyNote>
    );
  const start = Math.max(0, Math.min(index - 3, tools.length - 7));
  const prompt = turns?.findLast(
    (t) => t.kind === "prompt" && t.messageSeq <= current.messageSeq,
  );
  const calls = allCalls ?? tools;
  const run = current.kind === "shell";
  const nextRun =
    !replay && (run || isEdit(current))
      ? calls.find(
          (t) =>
            t.seq > current.seq &&
            t.kind === "shell" &&
            (!run || (!!current.detail && t.detail === current.detail)),
        )
      : undefined;
  const edits =
    run && !replay
      ? calls.filter(
          (t) =>
            isEdit(t) &&
            t.seq > current.seq &&
            (!nextRun || t.seq < nextRun.seq),
        )
      : [];
  const previousRun = history
    ? calls.findLast((t) => t.kind === "shell" && t.seq < current.seq)
    : undefined;
  const related = edits.slice(0, 5);
  if (previousRun) related.push(previousRun);
  if (nextRun) related.push(nextRun);
  const color = toolColor(current.kind);
  const failures = lanes.find((l) => l.kind === "failures")?.positions;
  const singleEdit = history && tools.length === 1;
  return (
    <div
      className={
        history ? "" : "overflow-hidden rounded-card border border-edge"
      }
    >
      <div
        hidden={singleEdit}
        className={
          history
            ? "flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-edge px-3 py-1"
            : "space-y-3 border-b border-edge px-3 py-4 sm:px-5"
        }
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="microlabel">
            {replay
              ? "Session replay · [ ] step · Space play · 0 rewind · + speed"
              : history
                ? "Edit history"
                : "Call order"}
          </h2>
          {replay && (
            <button
              type="button"
              className="trace-link text-xs"
              aria-expanded={showTracks}
              onClick={() => setShowTracks(!showTracks)}
            >
              {showTracks ? "Hide tracks" : "Show tracks"}
            </button>
          )}
          {failures && (
            <button
              type="button"
              className="font-mono text-xs text-warn"
              aria-label="Next failure"
              onClick={() =>
                select(failures.find((i) => i > index) ?? failures[0])
              }
            >
              {failures.length} failed · Next ↗
            </button>
          )}
          <div className="ml-auto flex items-center gap-1 text-xs text-accent sm:gap-3">
            {replay && (
              <button
                type="button"
                aria-label="First event"
                title="First event"
                className="rounded-control px-2 py-1 hover:bg-surface-2 disabled:text-ink-faint"
                disabled={index === 0}
                onClick={() => select(0)}
              >
                ↤
              </button>
            )}
            <button
              type="button"
              className="rounded-control p-1 hover:bg-surface-2 disabled:text-ink-faint"
              disabled={index === 0}
              onClick={() => select(index - 1)}
            >
              ← Previous
            </button>
            <button
              type="button"
              onClick={() => setSpeed(speed === 4 ? 1 : speed * 2)}
              className="rounded-control bg-surface-2 px-2 py-1 font-mono text-ink"
              aria-label="Playback speed"
            >
              {speed}×
            </button>
            <button
              type="button"
              className="rounded-control p-1 hover:bg-surface-2 disabled:text-ink-faint"
              disabled={last}
              onClick={() => select(index + 1)}
            >
              Next →
            </button>
          </div>
          <span className="font-mono text-xs text-ink-dim">
            {index + 1} / {tools.length}
          </span>
        </div>
        <div className={history ? "min-w-44 flex-1" : ""}>
          {showTracks && !history && tools.length >= 5 && (
            <div
              className="ml-26 mb-1"
              style={{ paddingInline: `${50 / tools.length}%` }}
            >
              <TimeAxis
                label={(f) => `#${1 + Math.round(f * (tools.length - 1))}`}
              />
            </div>
          )}
          {showTracks &&
            !history &&
            lanes.map(({ kind, path, positions }) => (
              <div className="flex items-center gap-2" key={kind}>
                <span
                  className="w-24 flex items-center justify-between truncate font-mono text-xs"
                  style={{ color: toolColor(kind) }}
                >
                  {kindLabel(kind)}
                  <span className="text-micro text-ink-faint">
                    {positions.length}
                  </span>
                </span>
                <button
                  type="button"
                  aria-label={
                    kind === "failures"
                      ? "Seek failed calls"
                      : `Next ${kindLabel(kind)}`
                  }
                  title={`${kindLabel(kind)} · ${positions.length} · Click to seek or press Enter to cycle`}
                  onClick={(e) =>
                    select(
                      trackTarget(
                        positions,
                        index,
                        tools.length,
                        e.currentTarget,
                        e.detail === 0 ? null : e.clientX,
                      ),
                    )
                  }
                  className="trace-scale trace-track flex-1 cursor-crosshair py-2 hover:bg-surface-2"
                >
                  <svg
                    aria-hidden
                    className="relative h-4 w-full"
                    viewBox={`0 0 ${tools.length} 1`}
                    preserveAspectRatio="none"
                  >
                    <path
                      d={path}
                      stroke={toolColor(kind)}
                      vectorEffect="non-scaling-stroke"
                      strokeWidth={Math.max(
                        1,
                        Math.min(18, 240 / tools.length),
                      )}
                    />
                  </svg>
                  <span
                    className="trace-cursor"
                    style={{ left: `${((index + 0.5) * 100) / tools.length}%` }}
                  />
                </button>
              </div>
            ))}
          <div className="flex items-center gap-2">
            <button
              type="button"
              className={
                history
                  ? "trace-link shrink-0"
                  : "w-24 rounded-control bg-accent py-2 text-xs font-semibold text-surface transition-opacity hover:opacity-90 disabled:bg-surface-2 disabled:text-ink-faint"
              }
              disabled={tools.length < 2}
              onClick={() => {
                if (last) setCursor(0);
                setPlaying(!playing);
              }}
            >
              {playing
                ? "Pause"
                : replay
                  ? last
                    ? "Restart"
                    : "Play"
                  : last
                    ? "Replay calls"
                    : "Play calls"}
            </button>
            <div className="relative flex min-w-0 flex-1 flex-col">
              <input
                type="range"
                aria-label={replay ? "Replay event" : "Tool call"}
                aria-valuetext={`${index + 1} of ${tools.length} · ${current.name} · message ${current.messageSeq}`}
                min={1}
                max={tools.length}
                value={index + 1}
                onChange={(e) => select(e.currentTarget.valueAsNumber - 1)}
                style={{
                  marginInline: history
                    ? 0
                    : `max(0px, calc(${50 / tools.length}% - 8px))`,
                }}
                className="min-w-0 cursor-pointer accent-accent"
              />
              {replay && !showTracks && (
                <svg
                  aria-hidden
                  className="pointer-events-none mt-1 h-2 w-full"
                  viewBox={`0 0 ${tools.length} 1`}
                  preserveAspectRatio="none"
                >
                  {lanes.map(({ kind, path }) => (
                    <path
                      key={kind}
                      d={path}
                      stroke={toolColor(kind)}
                      vectorEffect="non-scaling-stroke"
                      strokeWidth={kind === "failures" ? 5 : 3}
                    />
                  ))}
                </svg>
              )}
            </div>
          </div>
        </div>
      </div>
      <div className={history ? "" : "instrument embedded"}>
        <div
          className={
            singleEdit
              ? "hidden"
              : history
                ? "flex overflow-x-auto"
                : "min-w-0 pb-2"
          }
        >
          {!history && (
            <div className="microlabel flex items-center justify-between border-b border-edge px-4 py-3">
              <span>{replay ? "Events" : "Tool calls"}</span>
              <span>
                {start + 1}–{Math.min(start + 7, tools.length)} of{" "}
                {tools.length}
              </span>
            </div>
          )}
          {tools.slice(start, start + 7).map((tool, i) => (
            <button
              type="button"
              key={`${tool.kind}:${tool.seq}`}
              aria-pressed={start + i === index}
              onClick={() => select(start + i)}
              className={
                history
                  ? "trace-row !w-auto !py-2 shrink-0 border-r border-r-edge"
                  : "trace-row"
              }
              title={tool.detail}
            >
              <span
                className={
                  history
                    ? "trace-meta flex gap-2"
                    : "grid grid-cols-[4.25rem_4rem_minmax(0,1fr)] items-center gap-2 font-mono text-xs sm:grid-cols-[5rem_6rem_minmax(0,1fr)] sm:text-data"
                }
              >
                <span className="text-ink-faint">
                  {localClock(tool.at ?? "") || `#${tool.seq}`}
                </span>
                <span
                  className="truncate"
                  style={{ color: toolColor(tool.kind) }}
                >
                  {tool.name}
                  {tool.status === "error" && (
                    <span className="text-warn"> ×</span>
                  )}
                </span>
                {!history && (
                  <span className="truncate">
                    {tool.detail || kindLabel(tool.kind)}
                  </span>
                )}
              </span>
            </button>
          ))}
        </div>
        <section
          aria-label="Selected call"
          className={
            history
              ? "space-y-3 bg-surface-1 p-3 wrap-anywhere"
              : "instrument-readout wrap-anywhere"
          }
        >
          <div className="flex flex-wrap items-center gap-3">
            <h2 className="font-mono text-sm font-semibold" style={{ color }}>
              {current.name}
            </h2>
            <span
              className={`font-mono text-xs ${current.status === "error" ? "text-warn" : "text-ink-dim"}`}
            >
              {current.status === "error" ? "Failed" : current.status}
            </span>
            {current.at && (
              <span className="trace-meta">{localClock(current.at)}</span>
            )}
            <div className="ml-auto flex items-center gap-2 text-xs text-ink-dim">
              Transcript <JumpButton seq={current.messageSeq} onJump={onJump} />
            </div>
            {!isTurn(current) && (
              <CallLinks
                agent={agent}
                sessionId={sessionId}
                call={current}
                tab={replay ? "replay" : history ? "files" : "trace"}
              />
            )}
          </div>
          {prompt && (
            <aside
              aria-label="Prompt context"
              className="rounded border-l-2 border-assistant bg-assistant/5 p-3 text-sm"
            >
              <button
                type="button"
                className="text-xs text-assistant"
                onClick={() => onJump(prompt.messageSeq)}
              >
                Prompt #{prompt.messageSeq} ↗
              </button>
              <p className="line-clamp-3">{prompt.detail}</p>
            </aside>
          )}
          {isTurn(current) ? (
            <p className="measure whitespace-pre-wrap wrap-anywhere leading-relaxed">
              {current.detail}
              {current.detail?.length === 320 && "…"}
            </p>
          ) : (
            <ToolExpansion
              key={current.seq}
              agent={agent}
              sessionId={sessionId}
              seq={current.seq}
              showResult
            />
          )}
          {related.length > 0 && (
            <div className="space-y-1">
              <div className="microlabel">
                {history ? "Nearby commands" : "Later calls"} · recorded order
              </div>
              {related.map((t) => {
                const label = (
                  <span className="block truncate">
                    #{t.seq} ·{" "}
                    {isEdit(t)
                      ? t.name
                      : run
                        ? "Same command"
                        : t === previousRun
                          ? "Previous command"
                          : "Next command"}{" "}
                    {t.status && (
                      <span
                        className={
                          t.status === "error" ? "text-warn" : "text-ink"
                        }
                      >
                        · {t.status}{" "}
                      </span>
                    )}
                    · {t.detail}
                  </span>
                );
                return history ? (
                  <Link
                    key={t.seq}
                    className="trace-link block text-xs"
                    title={t.detail}
                    to="/sessions/$agent/$sessionId"
                    params={{ agent, sessionId }}
                    search={{ tab: "trace", call: t.seq }}
                  >
                    {label}
                  </Link>
                ) : (
                  <button
                    key={t.seq}
                    className="trace-link block w-full text-left text-xs"
                    onClick={() => select(tools.indexOf(t))}
                  >
                    {label}
                  </button>
                );
              })}
              {edits.length > 5 && (
                <div className="trace-meta">{edits.length - 5} more edits</div>
              )}
            </div>
          )}
        </section>
      </div>
    </div>
  );
}
