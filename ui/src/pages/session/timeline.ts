import type { TranscriptMessage, ToolCallRow } from "../../api";

export type Lens = "all" | "talk" | "prompts" | "tools" | "events";

export function isPrompt(m: TranscriptMessage) {
  return m.timeline?.type === "prompt";
}
export function speech(m: TranscriptMessage) {
  return isPrompt(m) || m.timeline?.type === "reply";
}

export function activityIndex(
  msgs: TranscriptMessage[],
  tools: Map<number, ToolCallRow[]>,
) {
  const groups = new Map<number, { calls: ToolCallRow[]; size: number }>();
  const results = new Map<number, TranscriptMessage[]>();
  for (const m of msgs) {
    const key = m.timeline?.group ?? m.seq;
    const group = groups.get(key) ?? { calls: [], size: 0 };
    group.size++;
    group.calls.push(...(tools.get(m.seq) ?? []));
    groups.set(key, group);
    const id = m.timeline?.resultOf;
    if (id !== undefined) {
      const list = results.get(id) ?? [];
      list.push(m);
      results.set(id, list);
    }
  }
  return { groups, results };
}

export function matches(
  m: TranscriptMessage,
  lens: Lens,
  needle: string,
  calls?: ToolCallRow[],
) {
  const t = m.timeline;
  const conversation = speech(m);
  if (lens === "prompts" && !isPrompt(m)) return false;
  if (lens === "talk" && !conversation) return false;
  if (lens === "tools" && !calls?.length && t?.type !== "result") return false;
  if (
    lens === "events" &&
    !t?.events?.length &&
    !t?.context &&
    (conversation || t?.type === "result" || t?.type === "activity")
  )
    return false;
  if (!needle) return true;
  const inspecting = lens === "tools" || lens === "events";
  if ((!inspecting || !conversation) && m.text.toLowerCase().includes(needle))
    return true;
  if (lens === "prompts" || lens === "talk") return false;
  return [
    t?.label,
    lens === "tools" ? undefined : t?.context,
    inspecting ? undefined : m.thinking,
    m.model,
    t?.alert,
    ...(lens === "events" ? [] : (calls ?? [])).flatMap((c) => [
      c.name,
      c.detail,
    ]),
    ...(lens === "tools" ? [] : (t?.events ?? [])).flatMap((e) => [
      e.kind,
      e.label,
      e.detail,
      e.status,
    ]),
  ].some((value) => value?.toLowerCase().includes(needle));
}
