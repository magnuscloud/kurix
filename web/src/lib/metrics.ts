// Types and helpers for the Prometheus history charts.

export type MetricRange = "1h" | "6h" | "24h";
export const RANGES: MetricRange[] = ["1h", "6h", "24h"];

export type Unit = "cores" | "bytes" | "bytesPerSec" | "percent" | "count";

export interface MetricSeries {
  name: string;
  kind?: "request" | "limit" | "capacity";
  /** [unix seconds, value] */
  points: [number, number][];
}

export interface MetricChart {
  metric: string;
  title: string;
  unit: Unit;
  range: MetricRange;
  step: number;
  series: MetricSeries[];
  source: string;
  target?: string;
  note?: string;
}

/** What /metrics/chart answers when there is no Prometheus to ask. */
export interface MetricUnavailable {
  unavailable: string;
}

export interface MetricsStatus {
  available: boolean;
  target?: string;
  configured?: boolean;
  reason?: string;
}

export type MetricScope = "node" | "pod" | "workload" | "namespace";

export interface MetricTarget {
  scope: MetricScope;
  kind?: string;
  namespace?: string;
  name?: string;
}

export const WORKLOAD_KINDS = ["Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job"];

/** The charts each scope offers, in display order. */
export function metricsFor(scope: MetricScope): string[] {
  return scope === "node" ? ["cpu", "memory", "network", "disk"] : ["cpu", "memory", "network", "restarts"];
}

/** The scope a described object gets charts for, or undefined for other kinds. */
export function targetOf(kind: string, group: string, namespace: string | undefined, name: string): MetricTarget | undefined {
  if (!group && kind === "Node") return { scope: "node", name };
  if (!group && kind === "Pod" && namespace) return { scope: "pod", namespace, name };
  if (!group && kind === "Namespace") return { scope: "namespace", namespace: name };
  if (namespace && ["apps", "batch"].includes(group) && WORKLOAD_KINDS.includes(kind)) {
    return { scope: "workload", kind, namespace, name };
  }
  return undefined;
}

const KIB = 1024;

/** A value with its unit, short enough for an axis label or a tooltip. */
export function formatValue(unit: Unit, v: number): string {
  const a = Math.abs(v);
  switch (unit) {
    case "cores":
      return a < 1 ? `${trim(v * 1000)}m` : `${trim(v)}`;
    case "percent":
      return `${trim(v)}%`;
    case "count":
      return `${Math.round(v)}`;
    case "bytesPerSec":
      return `${bytes(v)}/s`;
    default:
      return bytes(v);
  }
}

function trim(n: number): string {
  const a = Math.abs(n);
  const s = a >= 100 ? n.toFixed(0) : a >= 10 ? n.toFixed(1) : n.toFixed(2);
  return s.includes(".") ? s.replace(/\.?0+$/, "") : s;
}

function bytes(v: number): string {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  let x = Math.abs(v);
  while (x >= KIB && i < units.length - 1) {
    x /= KIB;
    i++;
  }
  return `${v < 0 ? "-" : ""}${trim(x)} ${units[i]}`;
}

/** Round tick values from 0 up to at least max (about `count` of them). */
export function niceTicks(max: number, count = 4): number[] {
  if (!(max > 0)) return [0, 1];
  const raw = max / count;
  const pow = Math.pow(10, Math.floor(Math.log10(raw)));
  const f = raw / pow;
  const step = (f <= 1 ? 1 : f <= 2 ? 2 : f <= 5 ? 5 : 10) * pow;
  const ticks: number[] = [];
  for (let v = 0; v < max + step * 0.999; v += step) ticks.push(+v.toFixed(10));
  return ticks;
}

/** Binary-unit ticks for byte axes (powers of 1024 look right: 256 MiB, 512 MiB). */
export function byteTicks(max: number, count = 4): number[] {
  if (!(max > 0)) return [0, 1];
  let unit = 1;
  while (max / unit >= KIB * 0.9 && unit < Math.pow(KIB, 4)) unit *= KIB;
  return niceTicks(max / unit, count).map((t) => t * unit);
}

export interface Domain {
  x0: number;
  x1: number;
  ticks: number[];
  y1: number;
}

/** The drawn area: x over all points, y from 0 to the top tick that covers the largest value. */
export function domain(series: MetricSeries[], unit: Unit): Domain {
  let x0 = Infinity;
  let x1 = -Infinity;
  let max = 0;
  for (const s of series) {
    for (const [t, v] of s.points) {
      if (t < x0) x0 = t;
      if (t > x1) x1 = t;
      if (v > max) max = v;
    }
  }
  if (!isFinite(x0)) {
    x0 = 0;
    x1 = 1;
  }
  if (x1 === x0) x1 = x0 + 1;
  const ticks = unit === "bytes" || unit === "bytesPerSec" ? byteTicks(max * 1.05) : unit === "percent" ? niceTicks(Math.max(max * 1.05, 1)) : niceTicks(max * 1.05);
  return { x0, x1, ticks, y1: ticks[ticks.length - 1] };
}

/** An SVG path through the points, breaking the line where samples are missing. */
export function linePath(points: [number, number][], sx: (t: number) => number, sy: (v: number) => number, gap: number): string {
  let d = "";
  let prev: number | undefined;
  for (const [t, v] of points) {
    const cmd = prev === undefined || t - prev > gap ? "M" : "L";
    d += `${cmd}${sx(t).toFixed(1)},${sy(v).toFixed(1)}`;
    prev = t;
  }
  return d;
}

/** The point of a series nearest to time t, or undefined when none is near. */
export function nearest(points: [number, number][], t: number, step: number): [number, number] | undefined {
  let best: [number, number] | undefined;
  let bd = Infinity;
  for (const p of points) {
    const d = Math.abs(p[0] - t);
    if (d < bd) {
      bd = d;
      best = p;
    }
  }
  return best && bd <= step * 1.5 ? best : undefined;
}

/** How close the last value of a series is to its limit (0..1+), if there is a limit. */
export function nearLimit(chart: MetricChart): { ratio: number; series: string } | undefined {
  const limit = chart.series.find((s) => s.kind === "limit");
  if (!limit || limit.points.length === 0) return undefined;
  const cap = limit.points[limit.points.length - 1][1];
  if (!(cap > 0)) return undefined;
  let best: { ratio: number; series: string } | undefined;
  for (const s of chart.series) {
    if (s.kind || s.points.length === 0) continue;
    const peak = Math.max(...s.points.map((p) => p[1]));
    if (!best || peak / cap > best.ratio) best = { ratio: peak / cap, series: s.name };
  }
  return best;
}
