// Pure helpers for the FinOps pages.
import type { FinOpsOpportunity, FinOpsRisk } from "./types";

/** Dollars: whole above $100, cents below. */
export function usd(v: number): string {
  if (!isFinite(v)) return "-";
  const a = Math.abs(v);
  if (a >= 100) return `$${Math.round(v).toLocaleString("en-US")}`;
  return `$${v.toFixed(2)}`;
}

/** Efficiency or share as a whole percent; "-" when unknown (negative). */
export function pct(v: number | undefined): string {
  if (v === undefined || v < 0 || !isFinite(v)) return "-";
  return `${Math.round(v)}%`;
}

export function cores(v: number): string {
  if (v < 1) return `${Math.round(v * 1000)}m`;
  return `${Number(v.toFixed(2))}`;
}

export function gib(v: number): string {
  if (v < 1) return `${Math.round(v * 1024)} MiB`;
  return `${v.toFixed(1)} GiB`;
}

export const RISK_TONE: Record<FinOpsRisk, string> = { Low: "healthy", Medium: "warning", High: "critical" };

export const TYPE_LABEL: Record<string, string> = {
  rightsize: "Right-size requests",
  idle: "Idle workload",
  "unused-pvc": "Unused volume",
  "unused-lb": "Unused load balancer",
  consolidate: "Consolidate nodes",
  spot: "Spot capacity",
  graviton: "Graviton (Arm)",
};

/** Efficiency colour: how much of what is requested is used. */
export function efficiencyTone(e: number): string {
  if (e < 0) return "unknown";
  if (e >= 60) return "healthy";
  if (e >= 30) return "warning";
  return "critical";
}

/** Splits the compute cost into three bar segments that add up to 100. */
export function computeSplit(used: number, idle: number, unallocated: number): { used: number; idle: number; unallocated: number } {
  const total = used + idle + unallocated;
  if (total <= 0) return { used: 0, idle: 0, unallocated: 0 };
  return { used: (100 * used) / total, idle: (100 * idle) / total, unallocated: (100 * unallocated) / total };
}

export function opportunitiesOf(ops: FinOpsOpportunity[], ns?: string): FinOpsOpportunity[] {
  return ns ? ops.filter((o) => o.namespace === ns) : ops;
}

/** Parses "m5.xlarge=0.2, t3.large 0.1" into overrides; null when invalid. */
export function parseOverrides(text: string): Record<string, number> | null {
  const out: Record<string, number> = {};
  for (const part of text.split(/[\n,;]+/)) {
    const p = part.trim();
    if (!p) continue;
    const m = p.match(/^([A-Za-z0-9_.-]+)\s*[=: ]\s*\$?([0-9]*\.?[0-9]+)$/);
    if (!m) return null;
    out[m[1]] = Number(m[2]);
  }
  return out;
}

export function overridesText(o?: Record<string, number>): string {
  return Object.entries(o ?? {})
    .map(([k, v]) => `${k}=${v}`)
    .join(", ");
}

export const PROVISIONER_LABEL: Record<string, string> = {
  karpenter: "Karpenter NodePool",
  "eks-managed": "EKS node group",
  "aks-pool": "AKS node pool",
  "self-managed": "Nodes",
};

/** One line about how a Karpenter NodePool is set up to save money. */
export function karpenterLine(k?: { found: boolean; consolidationPolicy?: string; consolidateAfter?: string; capacityTypes?: string[]; archs?: string[]; blocked?: string }): string {
  if (!k || !k.found) return "NodePool settings could not be read";
  const parts = [`consolidation ${k.consolidationPolicy || "not set"}${k.consolidateAfter ? ` after ${k.consolidateAfter}` : ""}`];
  if (k.capacityTypes?.length) parts.push(`capacity ${k.capacityTypes.join("/")}`);
  if (k.archs?.length) parts.push(k.archs.join("/"));
  return parts.join(" · ");
}
