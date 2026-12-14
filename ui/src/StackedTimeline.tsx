import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
  type RefObject,
} from "react";
import * as echarts from "echarts/core";
import { BarChart } from "echarts/charts";
import {
  DataZoomComponent,
  GridComponent,
  TooltipComponent,
} from "echarts/components";
import { CanvasRenderer } from "echarts/renderers";
import { cssColor, useResolvedTheme } from "./theme";
import { EmptyNote, Panel } from "./ui";
import { utcDay } from "./time";

echarts.use([
  BarChart,
  GridComponent,
  TooltipComponent,
  DataZoomComponent,
  CanvasRenderer,
]);

// Canvas renderers can't consume CSS variables, so the chrome palette
// resolves from the design tokens at option-build time.
function chromePalette() {
  return {
    surface: cssColor("--color-surface-1"),
    surface2: cssColor("--color-surface-2"),
    ink: cssColor("--color-ink"),
    inkDim: cssColor("--color-ink-dim"),
    edge: cssColor("--color-edge"),
    accent: cssColor("--color-accent"),
    warn: cssColor("--color-warn"),
  };
}
type ChromePalette = ReturnType<typeof chromePalette>;

function withAlpha(rgb: string, alpha: number): string {
  return rgb.replace("rgb(", "rgba(").replace(")", `, ${alpha})`);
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
type DragSelection = { startX: number; currentX: number };

// Shared by ECharts and the pointer-selection overlay so a drag is accepted
// only over the actual plot, never over its axes or the zoom slider.
const CHART_GRID = { left: 60, right: 16, top: 26, bottom: 48 } as const;
const MIN_DRAG_PX = 4;

function dayMs(day: string): number {
  return Date.parse(`${day}T00:00:00Z`);
}

function allDays(series: TimelineSeries[]): string[] {
  return Array.from(
    new Set(series.flatMap((s) => Array.from(s.byDay.keys()))),
  ).toSorted();
}

interface OptionInputs {
  series: TimelineSeries[];
  days: string[];
  pal: ChromePalette;
  colors: Map<string, string>;
  peakFormat: (v: number) => string;
  valueFormat: (v: number) => string;
  axisFormat: (v: number) => string;
}

function buildOption({
  series,
  days,
  pal,
  colors,
  peakFormat,
  valueFormat,
  axisFormat,
}: OptionInputs) {
  // A little air at both ends so the first and last day's bar is drawn
  // whole rather than half-clipped by the grid edge — on a time axis the
  // extreme values land exactly ON the boundary.
  const lo = dayMs(days[0]);
  const hi = dayMs(days[days.length - 1]);
  const pad = Math.max((hi - lo) * 0.02, 12 * 60 * 60 * 1000);
  let peak = 0;
  let peakDay = "";
  let peakSeries = "";
  for (const day of days) {
    let total = 0;
    for (const s of series) {
      total += s.byDay.get(day)?.value ?? 0;
      if (total > peak) {
        peak = total;
        peakDay = day;
        peakSeries = s.name;
      }
    }
  }

  return {
    backgroundColor: "transparent",
    useUTC: true,
    textStyle: { fontFamily: "ui-monospace, Menlo, monospace" },
    grid: CHART_GRID,
    tooltip: {
      trigger: "axis",
      axisPointer: { type: "shadow" },
      backgroundColor: pal.surface2,
      borderColor: pal.edge,
      textStyle: { color: pal.ink, fontSize: 12 },
      valueFormatter: (v: unknown) =>
        typeof v === "number" && v > 0 ? valueFormat(v) : "—",
    },
    // A TIME axis, not a category axis. As categories, every day the data
    // happened to contain sat one bar-width from the next, so a gap of a
    // year between two active days rendered exactly like a gap of one day
    // — the timeline was not to scale, and the shape of activity over
    // time is the entire reason this chart exists.
    xAxis: {
      type: "time",
      min: lo - pad,
      max: hi + pad,
      axisLine: { lineStyle: { color: pal.edge } },
      axisTick: { show: false },
      minInterval: 86_400_000,
      splitNumber: hi - lo < 14 * 86_400_000 ? 14 : 6,
      axisLabel: {
        color: pal.inkDim,
        fontSize: 11,
        hideOverlap: true,
        formatter: hi - lo < 31 * 86_400_000 ? "{dd}" : undefined,
      },
    },
    yAxis: {
      type: "value",
      splitNumber: 2,
      axisLabel: { color: pal.inkDim, fontSize: 11, formatter: axisFormat },
      splitLine: { lineStyle: { color: pal.edge } },
    },
    dataZoom: [
      // Wheel zoom remains available, but mouse-drag panning is disabled so
      // an unmodified drag can always mean selecting a visible range.
      { type: "inside", moveOnMouseMove: false },
      {
        type: "slider",
        height: 12,
        bottom: 10,
        moveHandleStyle: { color: pal.edge },
        moveHandleSize: 3,
        borderColor: pal.edge,
        backgroundColor: pal.surface,
        fillerColor: withAlpha(pal.accent, 0.15),
        handleStyle: { color: pal.accent, borderColor: pal.accent },
        // The data shadow drew a filled silhouette of the series inside
        // the slider; at a handful of points it read as a stray triangle
        // rather than a preview of anything.
        showDataShadow: false,
        textStyle: { color: pal.inkDim, fontSize: 10 },
      },
    ],
    series: series.map((s) => ({
      name: s.name,
      type: "bar",
      stack: "total",
      data: days.map((d) => {
        const point = s.byDay.get(d);
        return {
          // A priced zero must not acquire the minimum height used for warnings.
          value: [dayMs(d), point?.value || (point?.incomplete ? 0 : null)],
          label:
            d === peakDay && peakSeries === s.name
              ? {
                  show: true,
                  position: "top",
                  color: pal.ink,
                  formatter: peakFormat(peak),
                  fontSize: 12,
                }
              : undefined,
          itemStyle:
            point?.incomplete && !(point.value > 0)
              ? { color: pal.warn, borderColor: pal.surface, borderWidth: 1 }
              : undefined,
        };
      }),
      color: colors.get(s.name),
      // 1px surface gap between stacked segments so adjacency never
      // rides on hue alone.
      itemStyle: { borderColor: pal.surface, borderWidth: 0.5 },
      barCategoryGap: "32%",
      barMaxWidth: 44,
      // Gives zero-value incomplete days a visible warning marker without
      // inventing a value.
      barMinHeight: 3,
      // Over a year-wide axis a single day is a sliver; this keeps it on
      // screen without inflating it into a claim about its duration.
      barMinWidth: 1,
      emphasis: { focus: "series" },
    })),
  };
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

// useEChart binds an ECharts instance to a container that may unmount
// and remount (filter changes swap queries and views). The instance is
// re-created whenever it is bound to a stale DOM node — reusing one
// across remounts renders into a detached element, i.e. a blank chart —
// and only series are replaced so live updates keep the user's zoom.
function useEChart(
  el: RefObject<HTMLDivElement | null>,
  option: Parameters<echarts.ECharts["setOption"]>[0] | null,
  deps: unknown[],
) {
  const chart = useRef<echarts.ECharts>(null);

  useEffect(() => {
    if (!el.current) return undefined;
    if (chart.current && chart.current.getDom() !== el.current) {
      chart.current.dispose();
      chart.current = null;
    }
    if (!option) {
      chart.current?.clear();
      return undefined;
    }
    chart.current ??= echarts.init(el.current);
    chart.current.setOption(option, { replaceMerge: ["series"] });
    // The container's height follows the data (bar count); without an
    // explicit resize the canvas keeps its old dimensions and paints
    // outside the panel.
    chart.current.resize();
    let raf = 0;
    const onResize = () => {
      if (raf) return;
      raf = window.requestAnimationFrame(() => {
        raf = 0;
        chart.current?.resize();
      });
    };
    window.addEventListener("resize", onResize);
    const ro =
      typeof ResizeObserver !== "undefined"
        ? new ResizeObserver(onResize)
        : null;
    ro?.observe(el.current);
    return () => {
      window.removeEventListener("resize", onResize);
      ro?.disconnect();
      if (raf) window.cancelAnimationFrame(raf);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);

  useEffect(
    () => () => {
      chart.current?.dispose();
      chart.current = null;
    },
    [],
  );

  return chart;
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
  /** Resolves a series' color when the option is built, so theme changes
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

// StackedTimeline is the app's daily stacked-bar explorer: one series per
// category on a real time axis, with range-select, wheel, and slider zoom,
// a reset control that appears only when zoomed, and CSV export. Pages
// fetch and shape the data; the chart behaves the same everywhere.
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
  const theme = useResolvedTheme();
  const [hidden, setHidden] = useState<string[]>([]);
  const colors = useMemo(
    () => new Map(series.map((s) => [s.name, colorOf(s.name)])),
    // The resolved canvas colors depend on the active theme.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [series, colorOf, theme],
  );
  const visible = useMemo(
    () => series.filter((s) => !hidden.includes(s.name)),
    [series, hidden],
  );
  // Memoized on the same inputs useEChart applies it for: the palette
  // resolves CSS variables through forced style recalculations, so
  // rebuilding it on every parent render (a table hover) was expensive.
  const option = useMemo(
    () =>
      series.length > 0
        ? buildOption({
            series: visible,
            days,
            pal: chromePalette(),
            colors,
            peakFormat: peakFormat ?? axisFormat,
            valueFormat,
            axisFormat,
          })
        : null,
    [series.length, visible, days, colors, peakFormat, valueFormat, axisFormat],
  );
  const chart = useEChart(el, option, [option]);
  const [drag, setDrag] = useState<DragSelection | null>(null);
  // The parent keys the chart by its outer filters, not by live data.
  useEffect(() => onRange(null), [onRange]);

  const lo = dayMs(days[0]);
  const hi = dayMs(days[days.length - 1]);
  useEffect(() => {
    const instance = chart.current;
    if (!instance || !Number.isFinite(lo)) return undefined;
    let timer: number | undefined;
    const syncZoom = () => {
      window.clearTimeout(timer);
      const raw = instance.getOption().dataZoom;
      const zoom = Array.isArray(raw) ? raw[0] : raw;
      if (!zoom || (zoom.start <= 0.001 && zoom.end >= 99.999)) {
        onRange(null);
        return;
      }
      const { startValue, endValue } = zoom;
      if (typeof startValue !== "number" || typeof endValue !== "number")
        return;
      // The API accepts inclusive days. Only include midnight samples inside
      // the selected interval, and coalesce wheel and slider events.
      const day = 86_400_000;
      // The time axis is padded so the outer bars aren't clipped. Never
      // widen the query to include dates in that padding.
      const since = utcDay(
        new Date(Math.max(lo, Math.ceil(startValue / day) * day)),
      );
      const until = utcDay(new Date(Math.max(lo, Math.min(endValue, hi))));
      timer = window.setTimeout(
        () => onRange({ since: since > until ? until : since, until }),
        120,
      );
    };
    instance.on("datazoom", syncZoom);
    return () => {
      window.clearTimeout(timer);
      instance.off("datazoom", syncZoom);
    };
  }, [chart, lo, hi, onRange]);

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

  const startSelection = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (event.button !== 0) return;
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
    if (!drag || !event.currentTarget.hasPointerCapture(event.pointerId))
      return;
    const point = pointInPlot(event);
    setDrag((current) =>
      current ? { ...current, currentX: point.x } : current,
    );
  };

  const finishSelection = (event: ReactPointerEvent<HTMLDivElement>) => {
    if (!drag || !event.currentTarget.hasPointerCapture(event.pointerId))
      return;
    const endX = pointInPlot(event).x;
    event.currentTarget.releasePointerCapture(event.pointerId);
    const left = Math.min(drag.startX, endX);
    const right = Math.max(drag.startX, endX);
    setDrag(null);
    if (right - left < MIN_DRAG_PX || !chart.current) return;
    const startValue = chart.current.convertFromPixel({ xAxisIndex: 0 }, left);
    const endValue = chart.current.convertFromPixel({ xAxisIndex: 0 }, right);
    chart.current.dispatchAction({ type: "dataZoom", startValue, endValue });
  };

  const resetZoom = () =>
    chart.current?.dispatchAction({ type: "dataZoom", start: 0, end: 100 });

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
          onPointerCancel={() => setDrag(null)}
        />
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
            {/* ECharts' original dataZoom back icon, retained while direct
                drag selection replaces its opt-in zoom control. */}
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
