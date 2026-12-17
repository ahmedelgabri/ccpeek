import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
  type WheelEvent as ReactWheelEvent,
} from "react";
import { useResolvedTheme } from "./theme";
import { EmptyNote, Panel } from "./ui";
import { DAY_MS, utcDay } from "./time";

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
type DragSelection = { startX: number; currentX: number };
type SliderDrag = {
  mode: "left" | "right" | "move";
  startClientX: number;
  startZoom: [number, number];
};

// Shared by the SVG chart and pointer-selection overlay so a drag is accepted
// only over the actual plot, never over its axes or the zoom slider.
const CHART_GRID = { left: 60, right: 16, top: 26, bottom: 48 } as const;
const CHART_HEIGHT = 192; // h-48
const SLIDER_HEIGHT = 12;
const SLIDER_BOTTOM = 10;
const MIN_DRAG_PX = 4;
const SHORT_MONTHS = [
  "Jan",
  "Feb",
  "Mar",
  "Apr",
  "May",
  "Jun",
  "Jul",
  "Aug",
  "Sep",
  "Oct",
  "Nov",
  "Dec",
];

function dayMs(day: string): number {
  return Date.parse(`${day}T00:00:00Z`);
}

function allDays(series: TimelineSeries[]): string[] {
  return Array.from(
    new Set(series.flatMap((s) => Array.from(s.byDay.keys()))),
  ).toSorted();
}

function niceUpper(maxVal: number): { max: number; ticks: number[] } {
  if (!(maxVal > 0)) return { max: 1, ticks: [0, 1] };
  const roughStep = maxVal / 2;
  const pow = 10 ** Math.floor(Math.log10(roughStep));
  const frac = roughStep / pow;
  const niceFrac = frac <= 1 ? 1 : frac <= 2 ? 2 : frac <= 5 ? 5 : 10;
  const step = niceFrac * pow;
  const top = Math.ceil(maxVal / step) * step;
  const ticks: number[] = [];
  for (let v = 0; v <= top + step * 1e-6; v += step) {
    ticks.push(Math.round(v * 1e9) / 1e9);
  }
  return { max: top, ticks };
}

function formatAxisTick(ms: number, spanMs: number): string {
  const d = new Date(ms);
  const dd = String(d.getUTCDate()).padStart(2, "0");
  if (spanMs < 31 * DAY_MS) return dd;
  const mon = SHORT_MONTHS[d.getUTCMonth()];
  if (spanMs < 240 * DAY_MS) return `${mon} ${dd}`;
  return `${d.getUTCFullYear()}-${String(d.getUTCMonth() + 1).padStart(2, "0")}`;
}

function buildXTicks(
  viewMin: number,
  viewMax: number,
  plotW: number,
): number[] {
  const span = viewMax - viewMin;
  if (!(span > 0) || plotW <= 0) return [];
  const maxLabels = Math.max(2, Math.floor(plotW / 72));
  const rawDays = Math.max(1, Math.ceil(span / DAY_MS / maxLabels));
  const candidates = [1, 2, 3, 5, 7, 14, 30, 60, 90, 180, 365];
  const stepDays =
    candidates.find((c) => c >= rawDays) ?? Math.ceil(rawDays / 30) * 30;
  const stepMs = stepDays * DAY_MS;
  const first = Math.ceil(viewMin / DAY_MS) * DAY_MS;
  const ticks: number[] = [];
  for (let t = first; t <= viewMax; t += stepMs) {
    ticks.push(t);
  }
  return ticks;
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
   *  re-resolve it cleanly. */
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

// StackedTimeline is the app's daily stacked-bar explorer: one series per
// category on a real UTC time axis, with range-select, wheel, and slider zoom,
// a reset control that appears only when zoomed, and CSV export.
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
  const [width, setWidth] = useState(640);
  const theme = useResolvedTheme();
  const [hidden, setHidden] = useState<string[]>([]);
  const [zoom, setZoom] = useState<[number, number] | null>(null);
  const [drag, setDrag] = useState<DragSelection | null>(null);
  const [sliderDrag, setSliderDrag] = useState<SliderDrag | null>(null);
  const [hoverDay, setHoverDay] = useState<string | null>(null);

  useEffect(() => {
    const node = el.current;
    if (!node) return undefined;
    const measure = () => {
      const w = node.getBoundingClientRect().width;
      if (w > 0) setWidth(w);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return undefined;
    const ro = new ResizeObserver(measure);
    ro.observe(node);
    return () => ro.disconnect();
  }, [series.length]);

  const colors = useMemo(
    () => new Map(series.map((s) => [s.name, colorOf(s.name)])),
    // Re-resolve CSS-token colors when the theme flips.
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
  const viewMin = zoom ? zoom[0] : fullMin;
  const viewMax = zoom ? zoom[1] : fullMax;

  const plotW = Math.max(1, width - CHART_GRID.left - CHART_GRID.right);
  const plotH = Math.max(1, CHART_HEIGHT - CHART_GRID.top - CHART_GRID.bottom);
  const viewSpan = Math.max(1, viewMax - viewMin);

  const xOf = (ms: number) =>
    CHART_GRID.left + ((ms - viewMin) / viewSpan) * plotW;
  const msOf = (x: number) =>
    viewMin + ((x - CHART_GRID.left) / plotW) * viewSpan;

  const applyZoom = (nextStart: number, nextEnd: number) => {
    if (!Number.isFinite(lo)) return;
    const clampedStart = Math.max(fullMin, Math.min(nextStart, fullMax));
    const clampedEnd = Math.max(fullMin, Math.min(nextEnd, fullMax));
    if (clampedEnd - clampedStart < 60_000) return;
    const fullSpan = fullMax - fullMin;
    if (
      clampedStart <= fullMin + fullSpan * 0.001 &&
      clampedEnd >= fullMax - fullSpan * 0.001
    ) {
      setZoom(null);
      onRange(null);
      return;
    }
    setZoom([clampedStart, clampedEnd]);
    // The API accepts inclusive days. Only include midnight samples inside
    // the selected interval, and never widen the query into axis padding.
    const since = utcDay(
      new Date(Math.max(lo, Math.ceil(clampedStart / DAY_MS) * DAY_MS)),
    );
    const until = utcDay(new Date(Math.max(lo, Math.min(clampedEnd, hi))));
    onRange({ since: since > until ? until : since, until });
  };

  const resetZoom = () => {
    setZoom(null);
    onRange(null);
  };

  // Precompute visible bars, stack heights, y-scale, and peak label.
  const chartData = useMemo(() => {
    if (!Number.isFinite(lo) || days.length === 0) {
      return null;
    }
    const visibleDays: { day: string; ms: number; total: number }[] = [];
    let peak = 0;
    let peakDay = "";
    for (const day of days) {
      const ms = dayMs(day);
      if (ms < viewMin - DAY_MS || ms > viewMax + DAY_MS) continue;
      let total = 0;
      for (const s of visible) {
        total += s.byDay.get(day)?.value ?? 0;
      }
      visibleDays.push({ day, ms, total });
      if (total > peak) {
        peak = total;
        peakDay = day;
      }
    }
    const yScale = niceUpper(peak);
    const pxPerDay = (DAY_MS / viewSpan) * plotW;
    const barW = Math.max(2, Math.min(44, pxPerDay * 0.68));
    const xTicks = buildXTicks(viewMin, viewMax, plotW);
    return { visibleDays, peak, peakDay, yScale, barW, xTicks };
  }, [days, lo, viewMin, viewMax, viewSpan, visible, plotW]);

  const pointInPlot = (event: ReactPointerEvent<HTMLDivElement>) => {
    const rect = event.currentTarget.getBoundingClientRect();
    return {
      x: Math.min(
        Math.max(event.clientX - rect.left, CHART_GRID.left),
        rect.width - CHART_GRID.right,
      ),
      y: event.clientY - rect.top,
      height: rect.height,
    };
  };

  const updateHover = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!chartData || chartData.visibleDays.length === 0) {
      setHoverDay(null);
      return;
    }
    const rect = event.currentTarget.getBoundingClientRect();
    const x = event.clientX - rect.left;
    const y = event.clientY - rect.top;
    if (
      x < CHART_GRID.left ||
      x > rect.width - CHART_GRID.right ||
      y < CHART_GRID.top ||
      y > rect.height - CHART_GRID.bottom
    ) {
      setHoverDay(null);
      return;
    }
    const targetMs = msOf(x);
    let best: string | null = null;
    let bestDist = Infinity;
    for (const d of chartData.visibleDays) {
      const dist = Math.abs(d.ms - targetMs);
      if (dist < bestDist) {
        bestDist = dist;
        best = d.day;
      }
    }
    const maxSnapPx = Math.max(chartData.barW, 18);
    if (best !== null && (bestDist / viewSpan) * plotW <= maxSnapPx) {
      setHoverDay(best);
    } else {
      setHoverDay(null);
    }
  };

  const startSelection = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (event.button !== 0 || sliderDrag) return;
    const point = pointInPlot(event);
    if (
      point.y < CHART_GRID.top ||
      point.y > point.height - CHART_GRID.bottom
    ) {
      return;
    }
    event.currentTarget.setPointerCapture(event.pointerId);
    setDrag({ startX: point.x, currentX: point.x });
  };

  const moveSelection = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (drag && event.currentTarget.hasPointerCapture(event.pointerId)) {
      const point = pointInPlot(event);
      setDrag((current) =>
        current ? { ...current, currentX: point.x } : current,
      );
      return;
    }
    updateHover(event);
  };

  const finishSelection = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!drag || !event.currentTarget.hasPointerCapture(event.pointerId))
      return;
    const endX = pointInPlot(event).x;
    event.currentTarget.releasePointerCapture(event.pointerId);
    const left = Math.min(drag.startX, endX);
    const right = Math.max(drag.startX, endX);
    setDrag(null);
    if (right - left < MIN_DRAG_PX) return;
    applyZoom(msOf(left), msOf(right));
  };

  const handleWheel = (event: ReactWheelEvent<HTMLDivElement>) => {
    if (!Number.isFinite(lo) || event.deltaY === 0) return;
    const rect = event.currentTarget.getBoundingClientRect();
    const y = event.clientY - rect.top;
    if (y < CHART_GRID.top || y > rect.height - CHART_GRID.bottom) return;
    const x = Math.min(
      Math.max(event.clientX - rect.left, CHART_GRID.left),
      rect.width - CHART_GRID.right,
    );
    const ratio = (x - CHART_GRID.left) / plotW;
    const factor = event.deltaY > 0 ? 1.25 : 0.8;
    const nextSpan = Math.min(
      fullMax - fullMin,
      Math.max(DAY_MS, viewSpan * factor),
    );
    const anchor = msOf(x);
    let nextStart = anchor - ratio * nextSpan;
    let nextEnd = nextStart + nextSpan;
    if (nextStart < fullMin) {
      nextStart = fullMin;
      nextEnd = fullMin + nextSpan;
    }
    if (nextEnd > fullMax) {
      nextEnd = fullMax;
      nextStart = fullMax - nextSpan;
    }
    applyZoom(nextStart, nextEnd);
  };

  // Bottom zoom slider pointer handlers.
  const fullSpan = Math.max(1, fullMax - fullMin);
  const sliderLeftPx =
    CHART_GRID.left + ((viewMin - fullMin) / fullSpan) * plotW;
  const sliderRightPx =
    CHART_GRID.left + ((viewMax - fullMin) / fullSpan) * plotW;
  const sliderTopY = CHART_HEIGHT - SLIDER_BOTTOM - SLIDER_HEIGHT;

  const startSliderDrag =
    (mode: SliderDrag["mode"]) => (event: ReactPointerEvent<SVGRectElement>) => {
      event.stopPropagation();
      event.currentTarget.setPointerCapture(event.pointerId);
      setSliderDrag({
        mode,
        startClientX: event.clientX,
        startZoom: [viewMin, viewMax],
      });
    };

  const moveSliderDrag = (event: ReactPointerEvent<SVGRectElement>) => {
    if (!sliderDrag || !event.currentTarget.hasPointerCapture(event.pointerId))
      return;
    event.stopPropagation();
    const dxMs = ((event.clientX - sliderDrag.startClientX) / plotW) * fullSpan;
    const [z0, z1] = sliderDrag.startZoom;
    if (sliderDrag.mode === "move") {
      const span = z1 - z0;
      const s = Math.max(fullMin, Math.min(z0 + dxMs, fullMax - span));
      applyZoom(s, s + span);
    } else if (sliderDrag.mode === "left") {
      const s = Math.max(fullMin, Math.min(z0 + dxMs, z1 - DAY_MS));
      applyZoom(s, z1);
    } else {
      const e = Math.min(fullMax, Math.max(z1 + dxMs, z0 + DAY_MS));
      applyZoom(z0, e);
    }
  };

  const endSliderDrag = (event: ReactPointerEvent<SVGRectElement>) => {
    if (!sliderDrag) return;
    event.stopPropagation();
    if (event.currentTarget.hasPointerCapture(event.pointerId)) {
      event.currentTarget.releasePointerCapture(event.pointerId);
    }
    setSliderDrag(null);
  };

  const hoveredEntry = useMemo(() => {
    if (!hoverDay) return null;
    const x = xOf(dayMs(hoverDay));
    const items = visible.map((s) => ({
      name: s.name,
      color: colors.get(s.name),
      point: s.byDay.get(hoverDay),
    }));
    return { day: hoverDay, x, items };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hoverDay, visible, colors, viewMin, viewSpan, plotW]);

  const peakFmt = peakFormat ?? axisFormat;
  const baselineY = CHART_GRID.top + plotH;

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
          onPointerDown={startSelection}
          onPointerMove={moveSelection}
          onPointerUp={finishSelection}
          onPointerLeave={() => setHoverDay(null)}
          onPointerCancel={() => setDrag(null)}
          onWheel={handleWheel}
        >
          {chartData && (
            <svg
              width={width}
              height={CHART_HEIGHT}
              className="block overflow-visible font-mono"
            >
              {/* Horizontal Y-axis gridlines & labels */}
              {chartData.yScale.ticks.map((tick) => {
                const y =
                  baselineY - (tick / chartData.yScale.max) * plotH;
                return (
                  <g key={tick}>
                    <line
                      x1={CHART_GRID.left}
                      x2={width - CHART_GRID.right}
                      y1={y}
                      y2={y}
                      stroke="var(--color-edge)"
                      strokeWidth={1}
                    />
                    <text
                      x={CHART_GRID.left - 8}
                      y={y + 4}
                      textAnchor="end"
                      fill="var(--color-ink-dim)"
                      fontSize={11}
                    >
                      {axisFormat(tick)}
                    </text>
                  </g>
                );
              })}

              {/* X-axis baseline & ticks */}
              <line
                x1={CHART_GRID.left}
                x2={width - CHART_GRID.right}
                y1={baselineY}
                y2={baselineY}
                stroke="var(--color-edge)"
                strokeWidth={1}
              />
              {chartData.xTicks.map((t) => {
                const x = xOf(t);
                return (
                  <text
                    key={t}
                    x={x}
                    y={baselineY + 14}
                    textAnchor="middle"
                    fill="var(--color-ink-dim)"
                    fontSize={11}
                  >
                    {formatAxisTick(t, viewSpan)}
                  </text>
                );
              })}

              {/* Hover shadow column */}
              {hoveredEntry && (
                <rect
                  x={Math.max(
                    CHART_GRID.left,
                    hoveredEntry.x - chartData.barW / 2 - 2,
                  )}
                  y={CHART_GRID.top}
                  width={chartData.barW + 4}
                  height={plotH}
                  fill="var(--color-surface-2)"
                  opacity={0.75}
                />
              )}

              {/* Stacked daily bars */}
              <g clipPath="url(#stacked-plot-clip)">
                <defs>
                  <clipPath id="stacked-plot-clip">
                    <rect
                      x={CHART_GRID.left}
                      y={0}
                      width={plotW}
                      height={baselineY}
                    />
                  </clipPath>
                </defs>
                {chartData.visibleDays.map(({ day, ms }) => {
                  const cx = xOf(ms);
                  const bx = cx - chartData.barW / 2;
                  let acc = 0;
                  let topY = baselineY;
                  const segments: ReactNode[] = [];
                  for (const s of visible) {
                    const pt = s.byDay.get(day);
                    if (!pt) continue;
                    const isWarnMarker = pt.incomplete && !(pt.value > 0);
                    if (!isWarnMarker && !(pt.value > 0)) continue;
                    const segH = isWarnMarker
                      ? 3
                      : Math.max(1, (pt.value / chartData.yScale.max) * plotH);
                    const y = isWarnMarker
                      ? topY - segH
                      : baselineY -
                        ((acc + pt.value) / chartData.yScale.max) * plotH;
                    const h = Math.max(isWarnMarker ? 3 : 1, topY - y);
                    acc += pt.value;
                    topY = y;
                    segments.push(
                      <rect
                        key={s.name}
                        x={bx}
                        y={y}
                        width={chartData.barW}
                        height={h}
                        fill={
                          isWarnMarker
                            ? "var(--color-warn)"
                            : (colors.get(s.name) ?? "var(--color-accent)")
                        }
                        stroke="var(--color-surface-1)"
                        strokeWidth={isWarnMarker ? 1 : 0.5}
                      />,
                    );
                  }
                  return (
                    <g key={day}>
                      {segments}
                      {day === chartData.peakDay && chartData.peak > 0 && (
                        <text
                          x={cx}
                          y={Math.max(12, topY - 6)}
                          textAnchor="middle"
                          fill="var(--color-ink)"
                          fontSize={12}
                        >
                          {peakFmt(chartData.peak)}
                        </text>
                      )}
                    </g>
                  );
                })}
              </g>

              {/* Bottom zoom slider */}
              <g>
                <rect
                  x={CHART_GRID.left}
                  y={sliderTopY}
                  width={plotW}
                  height={SLIDER_HEIGHT}
                  rx={2}
                  fill="var(--color-surface-1)"
                  stroke="var(--color-edge)"
                  strokeWidth={1}
                />
                <rect
                  x={sliderLeftPx}
                  y={sliderTopY}
                  width={Math.max(4, sliderRightPx - sliderLeftPx)}
                  height={SLIDER_HEIGHT}
                  fill="var(--color-accent)"
                  fillOpacity={0.18}
                  className="cursor-grab active:cursor-grabbing"
                  onPointerDown={startSliderDrag("move")}
                  onPointerMove={moveSliderDrag}
                  onPointerUp={endSliderDrag}
                  onPointerCancel={endSliderDrag}
                />
                <rect
                  x={sliderLeftPx - 3}
                  y={sliderTopY - 1}
                  width={6}
                  height={SLIDER_HEIGHT + 2}
                  rx={1}
                  fill="var(--color-accent)"
                  className="cursor-ew-resize"
                  onPointerDown={startSliderDrag("left")}
                  onPointerMove={moveSliderDrag}
                  onPointerUp={endSliderDrag}
                  onPointerCancel={endSliderDrag}
                />
                <rect
                  x={sliderRightPx - 3}
                  y={sliderTopY - 1}
                  width={6}
                  height={SLIDER_HEIGHT + 2}
                  rx={1}
                  fill="var(--color-accent)"
                  className="cursor-ew-resize"
                  onPointerDown={startSliderDrag("right")}
                  onPointerMove={moveSliderDrag}
                  onPointerUp={endSliderDrag}
                  onPointerCancel={endSliderDrag}
                />
              </g>
            </svg>
          )}
        </div>
        {hoveredEntry && !drag && (
          <div
            aria-hidden
            className="pointer-events-none absolute top-2 z-20 rounded border border-edge bg-surface-2 px-2.5 py-1.5 font-mono text-xs text-ink shadow-sm"
            style={{
              left:
                hoveredEntry.x > width * 0.65
                  ? Math.max(CHART_GRID.left, hoveredEntry.x - 180)
                  : Math.min(width - 180, hoveredEntry.x + 12),
            }}
          >
            <div className="mb-1 text-ink-dim">{hoveredEntry.day}</div>
            {hoveredEntry.items.map((it) => (
              <div
                key={it.name}
                className="flex items-center justify-between gap-4 tabular-nums"
              >
                <span className="flex items-center gap-1.5">
                  <span
                    className="inline-block h-2 w-2 rounded-full"
                    style={{ backgroundColor: it.color }}
                  />
                  {it.name}
                </span>
                <span>
                  {it.point && it.point.value > 0
                    ? valueFormat(it.point.value)
                    : "—"}
                </span>
              </div>
            ))}
          </div>
        )}
        {drag && (
          <div
            aria-hidden
            className="pointer-events-none absolute border border-accent bg-accent/15"
            style={{
              left: Math.min(drag.startX, drag.currentX),
              top: CHART_GRID.top,
              bottom: CHART_GRID.bottom,
              width: Math.abs(drag.currentX - drag.startX),
            }}
          />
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
