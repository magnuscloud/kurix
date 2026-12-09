// Thin read-only client for the Kurix engine API.
import type { ClusterHealth, DeploymentInfo, EventInfo, Info, NodeInfo, PodInfo } from "./types";

const BASE = "/api/v1";

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message);
  }
}

async function get<T>(path: string, params: Record<string, string | number | undefined> = {}, signal?: AbortSignal): Promise<T> {
  const qs = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== "") qs.set(k, String(v));
  }
  const url = `${BASE}${path}${qs.size ? `?${qs}` : ""}`;
  const res = await fetch(url, { signal, headers: { Accept: "application/json" } });
  if (!res.ok) {
    let msg = res.statusText;
    try {
      msg = ((await res.json()) as { error?: string }).error ?? msg;
    } catch {
      /* non-JSON error body */
    }
    throw new ApiError(msg, res.status);
  }
  return (await res.json()) as T;
}

export const api = {
  info: (signal?: AbortSignal) => get<Info>("/info", {}, signal),
  health: (signal?: AbortSignal) => get<ClusterHealth>("/health", {}, signal),
  nodes: (signal?: AbortSignal) => get<NodeInfo[]>("/nodes", {}, signal),
  pods: (namespace?: string, signal?: AbortSignal) => get<PodInfo[]>("/pods", { namespace }, signal),
  deployments: (namespace?: string, signal?: AbortSignal) =>
    get<DeploymentInfo[]>("/deployments", { namespace }, signal),
  events: (opts: { namespace?: string; warningsOnly?: boolean; limit?: number }, signal?: AbortSignal) =>
    get<EventInfo[]>(
      "/events",
      { namespace: opts.namespace, type: opts.warningsOnly ? "Warning" : undefined, limit: opts.limit },
      signal,
    ),
};
