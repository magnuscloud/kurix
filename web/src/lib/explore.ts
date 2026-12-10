import type { ExploreColumn, ResourceType } from "./types";

export type Tone = "ok" | "warn" | "bad" | "";

const OK = /^(running|active|bound|ready|completed|complete|succeeded|available|true|normal|healthy|approved|established|synced|valid)$/i;
const BAD = /(error|fail|backoff|crashloop|evicted|oom|unknown|notready|lost|invalid|denied|unhealthy|imagepull|errimage)/i;
const WARN = /(pending|creating|init:|terminating|waiting|progressing|suspended|containercreating|podinitializing|released|warning|degraded)/i;

/**
 * Colours a status-like cell: green for healthy words, amber for in-progress
 * ones, red for failures. Only columns that carry a status are coloured.
 */
export function cellTone(column: string, value: unknown): Tone {
  if (typeof value !== "string" && typeof value !== "number") return "";
  const v = String(value).trim();
  const c = column.toLowerCase();
  if (c === "ready" || c === "available" || c === "up-to-date") {
    const m = /^(\d+)\/(\d+)$/.exec(v);
    if (m) {
      if (m[1] === m[2]) return m[2] === "0" ? "" : "ok";
      return m[1] === "0" ? "bad" : "warn";
    }
    if (v === "True") return "ok";
    if (v === "False") return "bad";
    return "";
  }
  if (c === "type" && v === "Warning") return "warn";
  if (!["status", "phase", "state", "reason"].includes(c)) return "";
  if (BAD.test(v)) return "bad";
  if (WARN.test(v)) return "warn";
  if (OK.test(v)) return "ok";
  return "";
}

/** Text of a table cell. */
export function cellText(v: unknown): string {
  if (v === null || v === undefined) return "";
  if (typeof v === "object") return JSON.stringify(v);
  return String(v);
}

/** Columns to show: the default ones, plus the wide ones when asked. */
export function visibleColumns(
  columns: ExploreColumn[],
  wide: boolean,
): { col: ExploreColumn; index: number }[] {
  return columns
    .map((col, index) => ({ col, index }))
    .filter(({ col }) => wide || !col.priority);
}

/** Groups types for the type list: built-in first, then custom by API group. */
export function groupTypes(
  types: ResourceType[],
  filter: string,
): { title: string; custom: boolean; types: ResourceType[] }[] {
  const f = filter.trim().toLowerCase();
  const keep = types.filter(
    (t) =>
      !f ||
      t.id.includes(f) ||
      t.kind.toLowerCase().includes(f) ||
      (t.shortNames ?? []).some((s) => s.includes(f)),
  );
  const builtin = keep.filter((t) => !t.custom);
  const out: { title: string; custom: boolean; types: ResourceType[] }[] = [];
  if (builtin.length) out.push({ title: "Built-in", custom: false, types: builtin });
  const groups = new Map<string, ResourceType[]>();
  for (const t of keep.filter((t) => t.custom)) {
    groups.set(t.group, [...(groups.get(t.group) ?? []), t]);
  }
  for (const g of [...groups.keys()].sort()) {
    out.push({ title: g, custom: true, types: groups.get(g)! });
  }
  return out;
}

const LEVEL = {
  bad: /\b(ERROR|ERR|FATAL|PANIC|CRITICAL|Exception)\b/,
  warn: /\b(WARN|WARNING)\b/,
};

/** CSS class that colours a log line by its level. */
export function logTone(line: string): string {
  if (LEVEL.bad.test(line)) return "log-bad";
  if (LEVEL.warn.test(line)) return "log-warn";
  return "";
}

/** Keeps a bounded number of lines, dropping the oldest. */
export function pushLines(buf: string[], add: string[], max: number): string[] {
  const out = buf.length + add.length > max ? buf.concat(add).slice(-max) : buf.concat(add);
  return out;
}

export function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}
