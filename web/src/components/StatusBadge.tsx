import type { Status } from "../lib/types";

export function StatusBadge({ status, label }: { status: Status | string; label?: string }) {
  const cls = String(status).toLowerCase();
  return <span className={`badge badge-${cls}`}>{label ?? status}</span>;
}
