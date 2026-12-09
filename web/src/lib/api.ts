// Thin read-only client for the Kurix engine API.
import type {
  Account,
  ClusterHealth,
  Configured,
  ContextInfo,
  DeploymentInfo,
  EventInfo,
  Info,
  Inventory,
  LoginJob,
  NodeInfo,
  PodInfo,
  Selection,
  SetupStatus,
  SSOConfig,
} from "./types";

const BASE = "/api/v1";

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message);
  }
}

async function parse<T>(res: Response): Promise<T> {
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

/**
 * POSTs to the local setup API. The X-Kurix-Request header and JSON body
 * are what the server checks to know the request came from this page.
 */
async function post<T>(path: string, body: unknown = {}, signal?: AbortSignal): Promise<T> {
  const res = await fetch(`${BASE}${path}`, {
    method: "POST",
    signal,
    headers: { Accept: "application/json", "Content-Type": "application/json", "X-Kurix-Request": "1" },
    body: JSON.stringify(body),
  });
  return parse<T>(res);
}

async function get<T>(path: string, params: Record<string, string | number | undefined> = {}, signal?: AbortSignal): Promise<T> {
  const qs = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== "") qs.set(k, String(v));
  }
  const url = `${BASE}${path}${qs.size ? `?${qs}` : ""}`;
  const res = await fetch(url, { signal, headers: { Accept: "application/json" } });
  return parse<T>(res);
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

/** Local onboarding API: AWS SSO sign-in, EKS discovery, contexts. */
export const setup = {
  status: (opts: { tools?: boolean } = {}, signal?: AbortSignal) =>
    get<SetupStatus>("/setup/aws/status", { tools: opts.tools === false ? 0 : undefined }, signal),
  login: (sso: SSOConfig) => post<LoginJob>("/setup/aws/login", sso),
  cancelLogin: () => post<{ ok: boolean }>("/setup/aws/login/cancel"),
  logout: () => post<{ ok: boolean }>("/setup/aws/logout"),
  accounts: (refresh = false, signal?: AbortSignal) =>
    get<{ accounts: Account[] | null; regions: string[] | null }>("/setup/aws/accounts", { refresh: refresh ? 1 : undefined }, signal),
  saveAccounts: (accounts: { id: string; role: string; skip: boolean }[], regions: string[]) =>
    post<{ accounts: Account[] | null; regions: string[] | null }>("/setup/aws/accounts", { accounts, regions }),
  discover: () => post<{ started: boolean }>("/setup/aws/discover"),
  cancelDiscover: () => post<{ ok: boolean }>("/setup/aws/discover/cancel"),
  inventory: (signal?: AbortSignal) => get<Inventory>("/setup/aws/inventory", {}, signal),
  configure: (clusters: Selection[]) => post<{ configured: Configured[]; kubeconfig: string }>("/setup/aws/configure", { clusters }),
  contexts: (signal?: AbortSignal) => get<{ contexts: ContextInfo[]; active: string }>("/setup/contexts", {}, signal),
  connect: (context: string) => post<{ context: string }>("/setup/connect", { context }),
};
