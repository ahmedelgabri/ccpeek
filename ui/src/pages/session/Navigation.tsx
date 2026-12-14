import type { CSSProperties } from "react";

// Controls show one-based positions in the current view, never archive IDs.
export function PositionSlider({
  label,
  index,
  count,
  detail,
  onSeek,
  style,
  vertical = false,
  title,
}: {
  label: string;
  index: number;
  count: number;
  detail: string;
  onSeek: (index: number) => void;
  style?: CSSProperties;
  vertical?: boolean;
  title?: string;
}) {
  return (
    <input
      type="range"
      min={1}
      max={count}
      value={index + 1}
      aria-label={label}
      aria-valuetext={`${index + 1} of ${count} · ${detail}`}
      aria-orientation={vertical ? "vertical" : "horizontal"}
      onChange={(e) => onSeek(e.currentTarget.valueAsNumber - 1)}
      title={title}
      style={style}
      className={
        vertical
          ? "absolute inset-0 h-full w-full cursor-pointer opacity-0 [writing-mode:vertical-lr]"
          : "block min-w-0 cursor-pointer accent-accent"
      }
    />
  );
}

export function NextFailure({
  count,
  label,
  onJump,
}: {
  count: number;
  label: string;
  onJump: () => void;
}) {
  return (
    <button
      type="button"
      className="rounded-control border border-warn/40 bg-warn/5 px-2 py-1 font-mono text-xs text-warn"
      aria-label={label}
      onClick={onJump}
    >
      {count} failed · Next ↗
    </button>
  );
}
