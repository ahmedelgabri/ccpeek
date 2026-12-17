import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, fmtCost, fmtCostDecimal, fmtCostExact } from "./api";
import {
  StackedTimeline,
  type TimelinePoint,
  type TimelineSeries,
  type TimelineSelection,
} from "./StackedTimeline";
import { cssColor, agentColor } from "./theme";

function seriesColor(agent: string) {
  return cssColor(agentColor(agent));
}

interface TimelineFilters {
  since?: string;
  until?: string;
  agent?: string;
  model?: string;
}

async function fetchDailyCostByAgent(
  f: TimelineFilters,
): Promise<TimelineSeries[]> {
  const rows =
    (await api.usage({
      group: "day-agent",
      agent: f.agent,
      since: f.since,
      until: f.until,
      model: f.model,
    })) ?? [];
  const byAgent = new Map<
    string,
    { total: number; byDay: Map<string, TimelinePoint> }
  >();
  for (const r of rows) {
    const agentName = r.agent || f.agent || "";
    if (!agentName) continue;
    let bucket = byAgent.get(agentName);
    if (!bucket) {
      bucket = { total: 0, byDay: new Map<string, TimelinePoint>() };
      byAgent.set(agentName, bucket);
    }
    bucket.total += r.costUSD;
    bucket.byDay.set(r.group, {
      value: r.costUSD,
      incomplete: Boolean(r.hasUnpriced),
    });
  }
  return [...byAgent.entries()]
    .filter(([, b]) => b.byDay.size > 0)
    .toSorted((a, b) => b[1].total - a[1].total)
    .map(([name, b]) => ({ name, byDay: b.byDay }));
}

const fmtAxisDollars = (v: number) => `$${v}`;

// CostTimeline is the cost explorer's one persistent graph: daily spend
// stacked by agent, following the page's date/agent/model filters. The
// rollup table below it stays the accessible/table view of the same data.
export function CostTimeline({
  since,
  until,
  agent,
  model,
  ...selection
}: TimelineFilters & TimelineSelection) {
  const { data, isLoading, error } = useQuery({
    queryKey: ["usage", "daily-by-agent", since, until, agent, model],
    queryFn: () => fetchDailyCostByAgent({ since, until, agent, model }),
    placeholderData: (prev) => prev,
  });
  const series = useMemo(() => data ?? [], [data]);
  return (
    <StackedTimeline
      key={JSON.stringify([since, until, agent, model])}
      {...selection}
      label="Daily cost by agent"
      unit="Daily cost · USD"
      peakFormat={fmtCost}
      series={series}
      loading={isLoading}
      error={error}
      emptyText="No cost recorded in this range."
      ariaLabel="Daily API-equivalent cost stacked by agent; drag across the plot to zoom into a time range; warning markers indicate incomplete cost coverage; the table below holds the same data"
      colorOf={seriesColor}
      valueFormat={fmtCostExact}
      axisFormat={fmtAxisDollars}
      csv={{
        filename: "ccpeek-daily-cost.csv",
        value: fmtCostDecimal,
        incompleteColumns: true,
      }}
      incompleteNote={
        <span
          className="font-mono text-meta text-warn"
          title="Warning-height markers are days with unpriced usage"
        >
          ● incomplete cost
        </span>
      }
    />
  );
}
