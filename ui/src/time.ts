// Timestamps cross the wire as UTC RFC3339 (Go's time.RFC3339). The UI
// used to render them by slicing the string — `ts.slice(11, 16)` — which
// prints UTC digits in a place the reader takes for local time: a 6pm PDT
// session showed "01:15" and grouped under the NEXT day's heading. These
// helpers parse the instant and render it in the viewer's zone.
//
// The two deliberately-UTC surfaces keep their own formatting and say so:
// the 5h blocks table ("5h window (UTC)") and the activity heatmap, whose
// day math is UTC because the API's activity days are UTC date strings.
//
// Everything above the divider below is LOCAL — the formatters the reader
// sees. Everything under it is the deliberately-UTC pair (utcDay, todayUTC)
// the heatmap grid, the tile sparklines and the date presets count with,
// because they key off UTC date strings the server produced. Three files
// had spelled that calendar rule out for themselves.

function parse(ts: string): Date | null {
  if (!ts) return null;
  const d = new Date(ts);
  // A malformed timestamp renders as nothing — never as "Invalid Date".
  return Number.isNaN(d.getTime()) ? null : d;
}

const pad = (n: number) => String(n).padStart(2, "0");

const day = (d: Date) =>
  `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
const hm = (d: Date) => `${pad(d.getHours())}:${pad(d.getMinutes())}`;
const hms = (d: Date) => `${hm(d)}:${pad(d.getSeconds())}`;

/** localDay is the YYYY-MM-DD the instant falls on in the viewer's zone —
 *  the key the sessions stream groups its day headings by, so a late
 *  evening session sits under the day the user lived it. */
export function localDay(ts: string): string {
  const d = parse(ts);
  return d ? day(d) : "";
}

/** localTime is local HH:MM, for list cells where the day is already
 *  established by a heading. */
export function localTime(ts: string): string {
  const d = parse(ts);
  return d ? hm(d) : "";
}

/** localClock is local HH:MM:SS — the transcript and the tool grids,
 *  where ordering inside a minute is the point. */
export function localClock(ts: string): string {
  const d = parse(ts);
  return d ? hms(d) : "";
}

/** fmtWhen is the compact local stamp: YYYY-MM-DD HH:MM. */
export function fmtWhen(ts: string): string {
  const d = parse(ts);
  return d ? `${day(d)} ${hm(d)}` : "";
}

/** fullWhen is the untruncated local timestamp with its zone named — the
 *  `title` behind every clipped time, so the exact instant stays
 *  recoverable. Undefined rather than "" so an unusable timestamp leaves
 *  no empty tooltip attribute behind. */
export function fullWhen(ts: string): string | undefined {
  const d = parse(ts);
  if (!d) return undefined;
  return d.toLocaleString(undefined, {
    dateStyle: "medium",
    timeStyle: "long",
  });
}

// ── UTC calendar ─────────────────────────────────────────────────────────
// The day keys, not the display formats: what the heatmap, the sparklines
// and the date presets index by.

export const DAY_MS = 24 * 60 * 60 * 1000;

/** utcDay is the YYYY-MM-DD an instant falls on in UTC — the key the API's
 *  activity days and `?since=`/`?until=` are written in. */
export function utcDay(d: Date): string {
  return d.toISOString().slice(0, 10);
}

/** todayUTC is midnight of the current UTC day, in epoch ms: the anchor
 *  every "last N days" run and the heatmap grid count back from. Local
 *  Date arithmetic mixed with utcDay shifts every cell by a day in zones
 *  far from UTC, so the anchor has to be UTC too. */
export function todayUTC(): number {
  const now = new Date();
  return Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate());
}

export function durationMs(session: {
  createdAt: string;
  modifiedAt: string;
}): number | null {
  const start = Date.parse(session.createdAt),
    end = Date.parse(session.modifiedAt);
  return end >= start ? end - start : null;
}

/** fmtDuration renders a span of milliseconds at the precision it
 *  deserves: a tool call reads in ms, a turn in seconds, a session in
 *  hours. Zero stays "0s" — nothing measured, not a fast measurement. */
export function fmtDuration(ms: number): string {
  if (ms > 0 && ms < 1_000) return `${Math.round(ms)}ms`;
  if (ms > 0 && ms < 10_000) return `${(ms / 1_000).toFixed(1)}s`;
  const seconds = Math.round(ms / 1_000);
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  const remainder = minutes % 60;
  if (hours < 24)
    return remainder > 0 ? `${hours}h ${remainder}m` : `${hours}h`;
  const days = Math.floor(hours / 24);
  return `${days}d ${hours % 24}h`;
}
