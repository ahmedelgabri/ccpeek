import { useEffect, useMemo, useState } from "react";
import type { ToolCallRow } from "../../api";
import { localClock } from "../../time";
import { EmptyNote, kindLabel, toolColor } from "../../ui";
import { JumpButton, ToolExpansion } from "./ToolExpansion";

// Some adapters omit timestamps. Use call order so a
// missing clock never moves an event to the beginning of a session.
function tracks(tools: ToolCallRow[]) {
  const lanes = new Map<string, number[]>();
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

export function Trace({
  tools,
  replay = false,
  initialCall,
  agent,
  sessionId,
  onJump,
}: {
  tools: ToolCallRow[];
  replay?: boolean;
  initialCall?: number;
  agent: string;
  sessionId: string;
  onJump: (seq: number) => void;
}) {
  const lanes = useMemo(() => tracks(tools), [tools]);
  const [cursor, setCursor] = useState(() =>
    initialCall === undefined
      ? 0
      : Math.max(
          0,
          tools.findIndex((t) => t.seq === initialCall),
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
  const current = tools[index];
  if (!current)
    return (
      <EmptyNote>
        {replay ? "No recorded turns or calls." : "No tool calls recorded."}
      </EmptyNote>
    );
  const start = Math.max(0, Math.min(index - 3, tools.length - 7));
  const color = toolColor(current.kind);
  const failures = lanes.find((l) => l.kind === "failures")?.positions;
  return (
    <div className="overflow-hidden rounded-card border border-edge">
      <div className="space-y-3 border-b border-edge px-3 py-4 sm:px-5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="microlabel">
            {replay ? "Session replay" : "Call order"}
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
        <div>
          {showTracks &&
            lanes.map(({ kind, path, positions }) => (
              <div className="flex items-center gap-2" key={kind}>
                <span
                  className="w-24 truncate font-mono text-xs"
                  style={{ color: toolColor(kind) }}
                >
                  {kindLabel(kind)}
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
                  className="relative min-w-0 flex-1 cursor-crosshair bg-[linear-gradient(var(--color-edge),var(--color-edge))] bg-[size:100%_1px] bg-center bg-no-repeat py-1.5 hover:bg-surface-2"
                >
                  <svg
                    aria-hidden
                    className="h-3 w-full"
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
                    className="absolute inset-y-0 border-l border-ink"
                    style={{ left: `${((index + 0.5) * 100) / tools.length}%` }}
                  />
                </button>
              </div>
            ))}
          <div className="mt-1 flex items-center gap-2">
            <button
              type="button"
              className="w-24 rounded-control bg-accent py-2 text-xs font-semibold text-surface transition-opacity hover:opacity-90 disabled:bg-surface-2 disabled:text-ink-faint"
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
                  marginInline: `max(0px, calc(${50 / tools.length}% - 8px))`,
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
      <div className="grid lg:grid-cols-[minmax(0,5fr)_minmax(0,6fr)]">
        <div className="min-w-0 pb-2">
          <div className="microlabel flex items-center justify-between border-b border-edge px-4 py-3">
            <span>{replay ? "Events" : "Tool calls"}</span>
            <span>
              {start + 1}–{Math.min(start + 7, tools.length)} of {tools.length}
            </span>
          </div>
          {tools.slice(start, start + 7).map((tool, i) => (
            <button
              type="button"
              key={`${tool.kind}:${tool.seq}`}
              aria-pressed={start + i === index}
              onClick={() => select(start + i)}
              className="grid w-full grid-cols-[4.25rem_4rem_minmax(0,1fr)] items-center gap-2 border-b border-l-2 border-b-edge/60 border-l-transparent px-3 py-2.5 text-left font-mono text-xs hover:bg-surface-2 aria-pressed:border-l-accent aria-pressed:bg-accent/10 sm:grid-cols-[5rem_6rem_minmax(0,1fr)] sm:text-data"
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
              <span className="truncate">
                {tool.detail || kindLabel(tool.kind)}
              </span>
            </button>
          ))}
        </div>
        <section
          aria-label="Selected call"
          className="min-w-0 space-y-4 border-edge bg-surface-1 p-4 wrap-anywhere max-lg:border-t sm:p-5 lg:border-l"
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
          </div>
          {current.kind === "prompt" || current.kind === "reply" ? (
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
        </section>
      </div>
    </div>
  );
}
