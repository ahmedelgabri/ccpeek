import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";
import { cssColor, useResolvedTheme } from "./theme";
import { EmptyNote, Panel } from "./ui";
import { DAY_MS, utcDay } from "./time";

function chromePalette() {
  return {
    surface: cssColor("--color-surface-1"),
    ink: cssColor("--color-ink"),
    inkDim: cssColor("--color-ink-dim"),
    edge: cssColor("--color-edge"),
    warn: cssColor("--color-warn"),
  };
}

/** One day of one series. `incomplete` marks a value known to be a lower
 *  bound (unpriced usage); a zero that is incomplete still draws, as a
 *  warning-height marker. */
export type TimelinePoint = { value: number; incomplete?: boolean };
export type TimelineSeries = {
  name: string;
  byDay: Map<string, TimelinePoint>;
};
export type TimelineRange = { since: string; until: string };
export type TimelineSelection = {
  range: TimelineRange | null;
  onRange: (range: TimelineRange | null) => void;
};

const CHART_HEIGHT = 192; // h-48
const MONO_FONT = "11px ui-monospace, Menlo, monospace";

function dayMs(day: string): number {
  return Date.parse(`${day}T00:00:00Z`);
}

function allDays(series: TimelineSeries[]): string[] {
  return Array.from(
    new Set(series.flatMap((s) => Array.from(s.byDay.keys()))),
  ).toSorted();
}

function csvCell(value: string): string {
  // Neutralize spreadsheet formula prefixes and quote per RFC 4180.
  const safe = /^[=+\-@\t\r]/.test(value) ? `'${value}` : value;
  if (/[",\r\n]/.test(safe)) {
    return `"${safe.replace(/"/g, '""')}"`;
  }
  return safe;
}

function downloadCSV(
  series: TimelineSeries[],
  filename: string,
  csvValue: (v: number) => string,
  incompleteColumns: boolean,
  days: string[],
) {
  const header = [
    "day",
    ...series.flatMap((s) =>
      incompleteColumns ? [s.name, `${s.name}_has_incomplete_cost`] : [s.name],
    ),
  ]
    .map(csvCell)
    .join(",");
  const lines = days.map((d) =>
    [
      d,
      ...series.flatMap((s) => {
        const point = s.byDay.get(d);
        const value = csvValue(point?.value ?? 0);
        return incompleteColumns
          ? [value, point?.incomplete ? "1" : "0"]
          : [value];
      }),
    ]
      .map(csvCell)
      .join(","),
  );
  const blob = new Blob([[header, ...lines].join("\n") + "\n"], {
    type: "text/csv",
  });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

interface StackedTimelineProps extends TimelineSelection {
  label: string;
  unit: string;
  peakFormat?: (value: number) => string;
  series: TimelineSeries[];
  loading: boolean;
  error?: unknown;
  emptyText: string;
  /** The plot's accessible name; it should say the data's table view is
   *  elsewhere on the page. */
  ariaLabel: string;
  /** Resolves a series' color when the chart renders, so theme changes
   *  re-resolve it. Canvas cannot read CSS variables. */
  colorOf: (name: string) => string;
  valueFormat: (v: number) => string;
  axisFormat: (v: number) => string;
  csv: {
    filename: string;
    value: (v: number) => string;
    /** Adds a `<series>_has_incomplete_cost` column per series. */
    incompleteColumns?: boolean;
  };
  /** Legend note shown when any point is incomplete. */
  incompleteNote?: ReactNode;
}

interface HoverState {
  day: string;
  leftPx: number;
  containerW: number;
}

// StackedTimeline is the app's daily stacked-bar explorer powered by uPlot:
// one series per category on a UTC time axis, with drag-to-zoom, wheel zoom,
// double-click / button reset, hover tooltips, and CSV export.
export function StackedTimeline({
  label,
  unit,
  peakFormat,
  series,
  loading,
  error,
  emptyText,
  ariaLabel,
  colorOf,
  valueFormat,
  axisFormat,
  csv,
  incompleteNote,
  range,
  onRange,
}: StackedTimelineProps) {
  const days = useMemo(() => allDays(series), [series]);
  const selectedDays = range
    ? days.filter((day) => day >= range.since && day <= range.until)
    : days;
  const hasIncomplete = series.some((s) =>
    selectedDays.some((day) => s.byDay.get(day)?.incomplete),
  );

  const el = useRef<HTMLDivElement>(null);
  const plotRef = useRef<uPlot | null>(null);
  const zoomRef = useRef<[number, number] | null>(null);
  const theme = useResolvedTheme();
  const [hidden, setHidden] = useState<string[]>([]);
  const [hover, setHover] = useState<HoverState | null>(null);

  const colors = useMemo(
    () => new Map(series.map((s) => [s.name, colorOf(s.name)])),
    // Re-resolve CSS-token colors when the active theme changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [series, colorOf, theme],
  );
  const visible = useMemo(
    () => series.filter((s) => !hidden.includes(s.name)),
    [series, hidden],
  );

  // The parent keys the chart by its outer filters, not by live data.
  useEffect(() => onRange(null), [onRange]);

  const lo = days.length > 0 ? dayMs(days[0]) : NaN;
  const hi = days.length > 0 ? dayMs(days[days.length - 1]) : NaN;
  const pad = Number.isFinite(lo)
    ? Math.max((hi - lo) * 0.02, 12 * 60 * 60 * 1000)
    : 0;
  const fullMin = lo - pad;
  const fullMax = hi + pad;

  const peakFmt = peakFormat ?? axisFormat;

  useEffect(() => {
    const container = el.current;
    if (!container || series.length === 0 || !Number.isFinite(lo)) {
      plotRef.current?.destroy();
      plotRef.current = null;
      return undefined;
    }

    const pal = chromePalette();
    const xs = days.map(dayMs);
    const totals = days.map((d) => {
      let sum = 0;
      for (const s of visible) sum += s.byDay.get(d)?.value ?? 0;
      return sum;
    });
    const fullSpan = Math.max(1, fullMax - fullMin);
    const shortRange = hi - lo < 31 * DAY_MS;

    const commitRange = (min: number, max: number) => {
      const clampedMin = Math.max(fullMin, Math.min(min, fullMax));
      const clampedMax = Math.max(fullMin, Math.min(max, fullMax));
      if (
        clampedMin <= fullMin + fullSpan * 0.001 &&
        clampedMax >= fullMax - fullSpan * 0.001
      ) {
        if (zoomRef.current !== null) {
          zoomRef.current = null;
          onRange(null);
        }
        return;
      }
      zoomRef.current = [clampedMin, clampedMax];
      // The API accepts inclusive UTC days. Include only midnight samples
      // inside the selected interval and never widen into axis padding.
      const since = utcDay(
        new Date(Math.max(lo, Math.ceil(clampedMin / DAY_MS) * DAY_MS)),
      );
      const until = utcDay(new Date(Math.max(lo, Math.min(clampedMax, hi))));
      onRange({ since: since > until ? until : since, until });
    };

    const opts: uPlot.Options = {
      width: Math.max(200, container.clientWidth || 640),
      height: CHART_HEIGHT,
      ms: 1,
      tzDate: (ts) => uPlot.tzDate(new Date(ts), "Etc/UTC"),
      padding: [26, 16, 0, 0],
      legend: { show: false },
      cursor: {
        y: false,
        points: { show: false },
        drag: { x: true, y: false, setScale: true, dist: 4 },
      },
      scales: {
        x: {
          time: true,
          range: (_u, min, max) => {
            if (
              !Number.isFinite(min) ||
              !Number.isFinite(max) ||
              (min <= lo && max >= hi)
            ) {
              return [fullMin, fullMax];
            }
            return [min, max];
          },
        },
        y: {
          auto: true,
          range: (_u, _min, dataMax) => [0, dataMax > 0 ? dataMax * 1.08 : 1],
        },
      },
      axes: [
        {
          stroke: pal.inkDim,
          font: MONO_FONT,
          grid: { show: false },
          ticks: { show: false },
          border: { show: true, stroke: pal.edge, width: 1 },
          size: 32,
          values: shortRange
            ? (_u, splits) =>
                splits.map((s) =>
                  String(new Date(s).getUTCDate()).padStart(2, "0"),
                )
            : undefined,
        },
        {
          stroke: pal.inkDim,
          font: MONO_FONT,
          size: 60,
          grid: { show: true, stroke: pal.edge, width: 1 },
          ticks: { show: false },
          values: (_u, splits) => splits.map((v) => axisFormat(v)),
        },
      ],
      series: [
        {},
        {
          paths: () => null,
          points: { show: false },
        },
      ],
      hooks: {
        setScale: [
          (u, key) => {
            if (key !== "x") return;
            const min = u.scales.x.min;
            const max = u.scales.x.max;
            if (typeof min !== "number" || typeof max !== "number") return;
            commitRange(min, max);
          },
        ],
        setCursor: [
          (u) => {
            if (u.select.width > 0) {
              setHover(null);
              return;
            }
            const idx = u.cursor.idx;
            if (idx == null || idx < 0 || idx >= days.length) {
              setHover(null);
              return;
            }
            const left = u.cursor.left;
            if (left == null || left < 0) {
              setHover(null);
              return;
            }
            setHover({
              day: days[idx],
              leftPx: u.bbox.left / uPlot.pxRatio + left,
              containerW: u.width,
            });
          },
        ],
        draw: [
          (u) => {
            const ctx = u.ctx;
            const dpr = uPlot.pxRatio;
            const { left, top, width: bw, height: bh } = u.bbox;
            const xMin = u.scales.x.min ?? fullMin;
            const xMax = u.scales.x.max ?? fullMax;
            const viewSpan = Math.max(1, xMax - xMin);
            const pxPerDay = (DAY_MS / viewSpan) * bw;
            const barW = Math.max(
              1 * dpr,
              Math.min(44 * dpr, pxPerDay * 0.68),
            );
            const baselineY = top + bh;

            ctx.save();
            ctx.beginPath();
            ctx.rect(left, 0, bw, baselineY);
            ctx.clip();

            let peak = 0;
            let peakX = 0;
            let peakTopY = baselineY;

            for (let i = 0; i < days.length; i++) {
              const ms = xs[i];
              if (ms < xMin - DAY_MS || ms > xMax + DAY_MS) continue;
              const cx = u.valToPos(ms, "x", true);
              const bx = Math.round(cx - barW / 2);
              const day = days[i];

              let acc = 0;
              let topY = baselineY;
              for (const s of visible) {
                const pt = s.byDay.get(day);
                if (!pt) continue;
                const isWarn = pt.incomplete && !(pt.value > 0);
                if (!isWarn && !(pt.value > 0)) continue;
                let nextY: number;
                if (isWarn) {
                  nextY = topY - 3 * dpr;
                } else {
                  acc += pt.value;
                  nextY = u.valToPos(acc, "y", true);
                }
                const segH = Math.max(isWarn ? 3 * dpr : 1 * dpr, topY - nextY);
                const segY = topY - segH;
                ctx.fillStyle = isWarn
                  ? pal.warn
                  : (colors.get(s.name) ?? pal.ink);
                ctx.fillRect(bx, segY, barW, segH);
                ctx.strokeStyle = pal.surface;
                ctx.lineWidth = (isWarn ? 1 : 0.5) * dpr;
                ctx.strokeRect(bx, segY, barW, segH);
                topY = segY;
              }
              if (acc > peak) {
                peak = acc;
                peakX = cx;
                peakTopY = topY;
              }
            }

            if (peak > 0) {
              ctx.font = `${12 * dpr}px ui-monospace, Menlo, monospace`;
              ctx.fillStyle = pal.ink;
              ctx.textAlign = "center";
              ctx.textBaseline = "bottom";
              ctx.fillText(
                peakFmt(peak),
                peakX,
                Math.max(14 * dpr, peakTopY - 4 * dpr),
              );
            }
            ctx.restore();
          },
        ],
      },
    };

    plotRef.current?.destroy();
    const plot = new uPlot(opts, [xs, totals], container);
    plotRef.current = plot;
    if (zoomRef.current) {
      plot.setScale("x", { min: zoomRef.current[0], max: zoomRef.current[1] });
    }

    // Wheel zoom centered on cursor X.
    const onWheel = (e: WheelEvent) => {
      if (e.deltaY === 0) return;
      e.preventDefault();
      const xMin = plot.scales.x.min ?? fullMin;
      const xMax = plot.scales.x.max ?? fullMax;
      const span = xMax - xMin;
      const factor = e.deltaY > 0 ? 1.25 : 0.8;
      const nextSpan = Math.min(fullSpan, Math.max(DAY_MS, span * factor));
      const rect = plot.over.getBoundingClientRect();
      const ratio = Math.min(
        1,
        Math.max(0, (e.clientX - rect.left) / Math.max(1, rect.width)),
      );
      const anchor = xMin + ratio * span;
      let nextMin = anchor - ratio * nextSpan;
      let nextMax = nextMin + nextSpan;
      if (nextMin < fullMin) {
        nextMin = fullMin;
        nextMax = fullMin + nextSpan;
      }
      if (nextMax > fullMax) {
        nextMax = fullMax;
        nextMin = fullMax - nextSpan;
      }
      plot.setScale("x", { min: nextMin, max: nextMax });
    };
    plot.over.addEventListener("wheel", onWheel, { passive: false });

    let raf = 0;
    const onResize = () => {
      if (raf) return;
      raf = window.requestAnimationFrame(() => {
        raf = 0;
        const w = container.clientWidth;
        if (w > 0 && plotRef.current) {
          plotRef.current.setSize({ width: w, height: CHART_HEIGHT });
        }
      });
    };
    window.addEventListener("resize", onResize);
    const ro =
      typeof ResizeObserver !== "undefined"
        ? new ResizeObserver(onResize)
        : null;
    ro?.observe(container);

    return () => {
      plot.over.removeEventListener("wheel", onWheel);
      window.removeEventListener("resize", onResize);
      ro?.disconnect();
      if (raf) window.cancelAnimationFrame(raf);
      plot.destroy();
      plotRef.current = null;
    };
  }, [
    series.length,
    visible,
    days,
    colors,
    theme,
    lo,
    hi,
    fullMin,
    fullMax,
    peakFmt,
    axisFormat,
    onRange,
  ]);

  const resetZoom = () => {
    zoomRef.current = null;
    if (plotRef.current && Number.isFinite(fullMin)) {
      plotRef.current.setScale("x", { min: fullMin, max: fullMax });
    }
    onRange(null);
  };

  return (
    <Panel className="mb-4 in-[.instrument]:mb-0">
      {series.length > 0 && (
        <div
          role="group"
          aria-label={label}
          className="trace-meta flex flex-wrap items-center gap-x-4 gap-y-2 px-4 pt-3"
        >
          {series.map((s) => {
            const shown = !hidden.includes(s.name);
            return (
              <button
                key={s.name}
                aria-pressed={shown}
                style={{ color: colors.get(s.name) }}
                className="series-key aria-[pressed=false]:opacity-50 aria-[pressed=false]:line-through"
                onClick={() =>
                  setHidden(
                    shown
                      ? [...hidden, s.name]
                      : hidden.filter((n) => n !== s.name),
                  )
                }
              >
                {s.name}
              </button>
            );
          })}
          <span className="ml-auto">{unit}</span>
        </div>
      )}
      {/* The container always mounts: unmounting it on an empty result
          made the whole page jump by the chart's height every time a
          filter emptied the range. */}
      <div className="relative">
        <div
          ref={el}
          className={`h-48 w-full cursor-crosshair select-none ${series.length === 0 ? "hidden" : ""}`}
          role="img"
          aria-label={ariaLabel}
          style={{ touchAction: "pan-y" }}
          onPointerLeave={() => setHover(null)}
        />
        {hover && (
          <div
            aria-hidden
            className="pointer-events-none absolute top-2 z-20 rounded border border-edge bg-surface-2 px-2.5 py-1.5 font-mono text-xs text-ink shadow-sm"
            style={{
              left:
                hover.leftPx > hover.containerW * 0.65
                  ? Math.max(60, hover.leftPx - 180)
                  : Math.min(hover.containerW - 180, hover.leftPx + 12),
            }}
          >
            <div className="mb-1 text-ink-dim">{hover.day}</div>
            {visible.map((s) => {
              const pt = s.byDay.get(hover.day);
              return (
                <div
                  key={s.name}
                  className="flex items-center justify-between gap-4 tabular-nums"
                >
                  <span className="flex items-center gap-1.5">
                    <span
                      className="inline-block h-2 w-2 rounded-full"
                      style={{ backgroundColor: colors.get(s.name) }}
                    />
                    {s.name}
                  </span>
                  <span>{pt && pt.value > 0 ? valueFormat(pt.value) : "—"}</span>
                </div>
              );
            })}
          </div>
        )}
        {range && (
          <button
            type="button"
            onClick={resetZoom}
            aria-label="Reset chart zoom"
            title="Reset chart zoom"
            className="absolute cursor-pointer top-3 right-3 z-10 flex h-[18px] w-[18px] items-center justify-center text-ink-dim hover:text-accent"
          >
            <svg
              aria-hidden
              viewBox="0 0 60 60"
              className="h-3.5 w-3.5 fill-none stroke-current"
            >
              <path
                d="M22 1.4 9.9 13.5l12.3 12.3M10.3 13.5h44.6v44.6H10.3v-26"
                strokeWidth="4"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </svg>
          </button>
        )}
      </div>
      {series.length > 0 && (
        <div className="trace-meta flex flex-wrap items-center gap-x-4 gap-y-1 px-4 pb-2">
          {hasIncomplete && incompleteNote}
          {range && (
            <span role="status">
              {range.since} – {range.until} UTC
            </span>
          )}
          <button
            type="button"
            className="ml-auto hover:text-ink"
            onClick={() =>
              downloadCSV(
                series,
                csv.filename,
                csv.value,
                Boolean(csv.incompleteColumns),
                selectedDays,
              )
            }
          >
            export CSV
          </button>
        </div>
      )}
      {series.length === 0 &&
        (error != null ? (
          <EmptyNote error={error} />
        ) : (
          <EmptyNote>{loading ? "Loading…" : emptyText}</EmptyNote>
        ))}
    </Panel>
  );
}
