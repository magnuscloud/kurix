/** Formats elapsed time like kubectl's AGE column (e.g. 45s, 12m, 5h, 3d). */
export function age(iso: string | undefined, now: Date = new Date()): string {
  if (!iso) return "-";
  const t = Date.parse(iso);
  if (Number.isNaN(t) || t <= 0) return "-";
  const s = Math.max(0, Math.floor((now.getTime() - t) / 1000));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 48 * 3600) return `${Math.floor(s / 3600)}h`;
  return `${Math.floor(s / 86400)}d`;
}

/** Converts Kubernetes memory quantities (Ki/Mi/Gi) into a readable GiB value. */
export function memory(q: string): string {
  const m = /^(\d+(?:\.\d+)?)(Ki|Mi|Gi|Ti|K|M|G|T)?$/.exec(q);
  if (!m) return q || "-";
  const n = parseFloat(m[1]);
  const factor: Record<string, number> = {
    Ki: 1024, Mi: 1024 ** 2, Gi: 1024 ** 3, Ti: 1024 ** 4, K: 1e3, M: 1e6, G: 1e9, T: 1e12,
  };
  const bytes = n * (m[2] ? factor[m[2]] : 1);
  return `${(bytes / 1024 ** 3).toFixed(1)} GiB`;
}

/** Case-insensitive match of a query against any of the given fields. */
export function matches(query: string, ...fields: (string | undefined)[]): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  return fields.some((f) => f?.toLowerCase().includes(q));
}
