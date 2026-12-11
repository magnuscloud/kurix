// Thin read-only client for the Kurix engine API.
import type {
  Account,
  AssessArea,
  AssessReport,
  FinOpsReport,
  FinOpsSettings,
  FleetOverview,
  ClusterHealth,
  ClusterList,
  Configured,
  ContextInfo,
  DeploymentInfo,
  Description,
  ExploreTable,
  ResourceType,
  EventInfo,
  Info,
  NamespaceAccess,
  NamespaceConfig,
  NamespaceDetail,
  NamespaceNetwork,
  NamespaceStorage,
  NamespaceUsage,
  NamespaceInfo,
  Inventory,
  LoginJob,
  NodeInfo,
  PodInfo,
  RCAReport,
  RCATarget,
  Selection,
  SetupStatus,
  SSOConfig,
} from "./types";
import type {
  MetricChart,
  MetricRange,
  MetricTarget,
  MetricUnavailable,
  MetricsStatus,
} from "./metrics";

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
async function post<T>(
  path: string,
  body: unknown = {},
  signal?: AbortSignal,
): Promise<T> {
  const res = await fetch(`${BASE}${path}`, {
    method: "POST",
    signal,
    headers: {
      Accept: "application/json",
      "Content-Type": "application/json",
      "X-Kurix-Request": "1",
    },
    body: JSON.stringify(body),
  });
  return parse<T>(res);
}

// Recent GETs, shared by every caller: a page that mounts right after a
// prefetch (or while another component loads the same data) gets the
// response that is already on its way instead of a second round trip.
// A request that is still running is shared by everyone who asks for it, and
// so is its answer for SHARE_MS after it arrives: several components ask for
// health or info at once, and one round trip serves them all.
const SHARE_MS = 1_500;
const recent = new Map<
  string,
  { at: number; settledAt?: number; promise: Promise<unknown> }
>();

/** Forgets shared responses, e.g. after switching to another cluster. */
export function clearShared() {
  recent.clear();
  warmed.clear();
}

// Responses fetched ahead of time. A page that opens within WARM_MS takes
// its response from here once (so later reloads and live updates still fetch
// fresh data) instead of waiting for the cluster.
const WARM_MS = 90_000;
let forceNext = false;

/**
 * The next requests skip every cache (this page's, the server's and the
 * saved copy): used by a page's Refresh button.
 */
export function forceRefresh() {
  forceNext = true;
  recent.clear();
  warmed.clear();
  window.setTimeout(() => {
    forceNext = false;
  }, 1_000);
}

const warmed = new Map<string, { at: number; promise: Promise<unknown> }>();

// Saved data. When the server answers a list view from its disk snapshot (it
// does so right after a restart, or while a cluster is still connecting), the
// answer carries X-Kurix-Cached-At. Pages show it at once, a banner says how
// old it is, and the pages are asked to refresh until live data arrives.
let cachedAt: string | undefined;
let refreshTimer: number | undefined;
const cachedListeners = new Set<() => void>();

export function subscribeCached(fn: () => void): () => void {
  cachedListeners.add(fn);
  return () => {
    cachedListeners.delete(fn);
  };
}

/** When the saved data on screen was taken, while any is shown. */
export function getCachedAt(): string | undefined {
  return cachedAt;
}

function setCachedAt(v: string | undefined) {
  if (cachedAt === v) return;
  cachedAt = v;
  cachedListeners.forEach((f) => f());
}

function noteResponse(r: Response): Response {
  const ts = r.headers.get("X-Kurix-Cached-At");
  if (ts) {
    if (!cachedAt || ts < cachedAt) setCachedAt(ts);
    if (refreshTimer === undefined) {
      // Ask the pages to refresh while saved data is shown, less often the
      // longer it lasts, and give up after ten minutes.
      const began = Date.now();
      let wait = 2_500;
      refreshTimer = window.setTimeout(function again() {
        refreshTimer = undefined;
        if (!cachedAt || Date.now() - began > 600_000) return;
        recent.clear();
        warmed.clear();
        window.dispatchEvent(new Event("kurix:refresh"));
        wait = Math.min(wait * 2, 30_000);
        refreshTimer = window.setTimeout(again, wait);
      }, wait);
    }
  } else if (
    cachedAt &&
    r.ok &&
    /\/(health|nodes|pods|deployments|events|assess|namespaces)/.test(r.url)
  ) {
    setCachedAt(undefined);
  }
  return r;
}

function warm(
  path: string,
  params: Record<string, string | number | undefined> = {},
): Promise<unknown> {
  const url = urlFor(path, params);
  const hit = warmed.get(url);
  if (hit && Date.now() - hit.at < WARM_MS) return hit.promise;
  const promise = fetch(url, { headers: { Accept: "application/json" } }).then(
    (r) => parse<unknown>(noteResponse(r)),
  );
  warmed.set(url, { at: Date.now(), promise });
  promise.catch(() => {
    if (warmed.get(url)?.promise === promise) warmed.delete(url);
  });
  return promise;
}

function urlFor(
  path: string,
  params: Record<string, string | number | undefined>,
): string {
  const qs = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== "") qs.set(k, String(v));
  }
  return `${BASE}${path}${qs.size ? `?${qs}` : ""}`;
}

function get<T>(
  path: string,
  params: Record<string, string | number | undefined> = {},
  signal?: AbortSignal,
): Promise<T> {
  const url = urlFor(path, params);
  const hit = recent.get(url);
  let promise: Promise<T>;
  const ahead = warmed.get(url);
  if (ahead) warmed.delete(url);
  if (ahead && Date.now() - ahead.at < WARM_MS) {
    promise = ahead.promise as Promise<T>;
    recent.set(url, { at: Date.now(), promise });
  } else if (
    hit &&
    (hit.settledAt === undefined || Date.now() - hit.settledAt < SHARE_MS)
  ) {
    promise = hit.promise as Promise<T>;
  } else {
    // Not tied to one caller's signal: others may share this response.
    const headers: Record<string, string> = { Accept: "application/json" };
    if (forceNext) headers["Cache-Control"] = "no-cache";
    promise = fetch(url, { headers }).then((r) => parse<T>(noteResponse(r)));
    const entry: {
      at: number;
      settledAt?: number;
      promise: Promise<unknown>;
    } = { at: Date.now(), promise };
    recent.set(url, entry);
    promise.then(
      () => {
        entry.settledAt = Date.now();
      },
      () => {
        if (recent.get(url)?.promise === promise) recent.delete(url);
      },
    );
  }
  if (!signal) return promise;
  return new Promise<T>((resolve, reject) => {
    if (signal.aborted)
      return reject(new DOMException("Aborted", "AbortError"));
    signal.addEventListener(
      "abort",
      () => reject(new DOMException("Aborted", "AbortError")),
      { once: true },
    );
    promise.then(resolve, reject);
  });
}

export const api = {
  info: (signal?: AbortSignal) => get<Info>("/info", {}, signal),
  health: (signal?: AbortSignal) => get<ClusterHealth>("/health", {}, signal),
  nodes: (signal?: AbortSignal) => get<NodeInfo[]>("/nodes", {}, signal),
  pods: (namespace?: string, signal?: AbortSignal) =>
    get<PodInfo[]>("/pods", { namespace }, signal),
  namespaces: (signal?: AbortSignal) =>
    get<NamespaceInfo[]>("/namespaces", {}, signal),
  namespace: (name: string, signal?: AbortSignal) =>
    get<NamespaceDetail>(`/namespaces/${encodeURIComponent(name)}`, {}, signal),
  /** Lazily loaded tabs of a namespace's detail (one request each). */
  nsConfig: (name: string, signal?: AbortSignal) =>
    get<NamespaceConfig>(
      `/namespaces/${encodeURIComponent(name)}/config`,
      {},
      signal,
    ),
  nsNetwork: (name: string, signal?: AbortSignal) =>
    get<NamespaceNetwork>(
      `/namespaces/${encodeURIComponent(name)}/network`,
      {},
      signal,
    ),
  nsStorage: (name: string, signal?: AbortSignal) =>
    get<NamespaceStorage>(
      `/namespaces/${encodeURIComponent(name)}/storage`,
      {},
      signal,
    ),
  nsAccess: (name: string, signal?: AbortSignal) =>
    get<NamespaceAccess>(
      `/namespaces/${encodeURIComponent(name)}/access`,
      {},
      signal,
    ),
  nsUsage: (name: string, signal?: AbortSignal) =>
    get<NamespaceUsage>(
      `/namespaces/${encodeURIComponent(name)}/usage`,
      {},
      signal,
    ),
  deployments: (namespace?: string, signal?: AbortSignal) =>
    get<DeploymentInfo[]>("/deployments", { namespace }, signal),
  events: (
    opts: { namespace?: string; warningsOnly?: boolean; limit?: number },
    signal?: AbortSignal,
  ) =>
    get<EventInfo[]>(
      "/events",
      {
        namespace: opts.namespace,
        type: opts.warningsOnly ? "Warning" : undefined,
        limit: opts.limit,
      },
      signal,
    ),
  rca: (t: RCATarget, signal?: AbortSignal) =>
    get<RCAReport>(
      "/rca",
      { namespace: t.namespace, kind: t.kind, name: t.name },
      signal,
    ),
  /** The assessment of every area; pages filter it, so they share one request. */
  assess: (includeSystem = false, signal?: AbortSignal) =>
    get<AssessReport>(
      "/assess",
      { system: includeSystem ? 1 : undefined },
      signal,
    ),
  /** Cost estimate and savings opportunities for the current cluster. */
  finops: (signal?: AbortSignal) => get<FinOpsReport>("/finops", {}, signal),
  finopsSettings: (signal?: AbortSignal) =>
    get<{ context: string; settings: FinOpsSettings }>("/finops/settings", {}, signal),
  /** The multi-cluster view; scan starts a background scan of every context. */
  clusters: (scan = false, signal?: AbortSignal) =>
    get<FleetOverview>("/clusters", { scan: scan ? 1 : undefined }, signal),
  /** Every resource type the cluster serves, custom resources included. */
  exploreTypes: (signal?: AbortSignal) =>
    get<ResourceType[]>("/explore/types", {}, signal),
  /** One page of objects of a type; q searches name and columns server-side. */
  exploreList: (
    o: {
      type: string;
      namespace?: string;
      q?: string;
      limit?: number;
      continue?: string;
      labelSelector?: string;
    },
    signal?: AbortSignal,
  ) => get<ExploreTable>("/explore/list", o, signal),
  describe: (
    type: string,
    namespace: string | undefined,
    name: string,
    signal?: AbortSignal,
  ) => get<Description>("/explore/describe", { type, namespace, name }, signal),
  objectYAML: (
    type: string,
    namespace: string | undefined,
    name: string,
    managed = false,
    signal?: AbortSignal,
  ) =>
    get<{ yaml: string }>(
      "/explore/yaml",
      { type, namespace, name, managed: managed ? 1 : undefined },
      signal,
    ),
  metricsStatus: (signal?: AbortSignal) =>
    get<MetricsStatus>("/metrics/status", {}, signal),
  metricsChart: (
    t: MetricTarget,
    metric: string,
    range: MetricRange,
    signal?: AbortSignal,
  ) =>
    get<MetricChart | MetricUnavailable>(
      "/metrics/chart",
      { ...t, metric, range },
      signal,
    ),
  explain: (t: RCATarget, signal?: AbortSignal) =>
    get<{ provider: string; markdown: string }>(
      "/explain",
      { namespace: t.namespace, kind: t.kind, name: t.name },
      signal,
    ),
};

/** URL that downloads a report: the cluster's, or one workload's RCA. */
export function reportURL(format: "md" | "pdf", t?: RCATarget): string {
  const qs = new URLSearchParams({ format });
  if (t) {
    qs.set("namespace", t.namespace);
    qs.set("kind", t.kind);
    qs.set("name", t.name);
  }
  return `${BASE}/report?${qs}`;
}

/** URL that downloads the assessment report, optionally of one area. */
export function assessReportURL(
  format: "md" | "pdf",
  area?: AssessArea,
  includeSystem = false,
): string {
  const qs = new URLSearchParams({ format, scope: "assessment" });
  if (area) qs.set("area", area);
  if (includeSystem) qs.set("system", "1");
  return `${BASE}/report?${qs}`;
}

/** URL that downloads the FinOps report. */
export function finopsReportURL(format: "md" | "pdf"): string {
  return `${BASE}/report?${new URLSearchParams({ format, scope: "finops" })}`;
}

/** Saves the person's pricing choices (one small local file; needs a browser on this machine). */
export async function saveFinopsSettings(s: FinOpsSettings): Promise<void> {
  const r = await fetch(`${BASE}/finops/settings`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-Kurix-Request": "1", Accept: "application/json" },
    body: JSON.stringify(s),
  });
  if (!r.ok) {
    let msg = `HTTP ${r.status}`;
    try {
      msg = ((await r.json()) as { error?: string }).error ?? msg;
    } catch {
      /* not JSON */
    }
    throw new Error(msg);
  }
  forceRefresh();
}

/** Kinds Kurix can diagnose. */
export const DIAGNOSABLE = [
  "Deployment",
  "StatefulSet",
  "DaemonSet",
  "Job",
  "CronJob",
  "Pod",
];

/** The RCA page for a workload. */
export function rcaPath(t: RCATarget): string {
  return `/rca/${encodeURIComponent(t.namespace)}/${encodeURIComponent(t.kind)}/${encodeURIComponent(t.name)}`;
}

/** The RCA target of a health finding ("ns/name"), if it can be diagnosed. */
export function findingTarget(f: {
  kind: string;
  name: string;
}): RCATarget | undefined {
  const i = f.name.indexOf("/");
  if (i < 0 || !DIAGNOSABLE.includes(f.kind)) return undefined;
  return {
    kind: f.kind,
    namespace: f.name.slice(0, i),
    name: f.name.slice(i + 1),
  };
}

/** Local onboarding API: AWS SSO sign-in, EKS discovery, contexts. */
export const setup = {
  status: (opts: { tools?: boolean } = {}, signal?: AbortSignal) =>
    get<SetupStatus>(
      "/setup/aws/status",
      { tools: opts.tools === false ? 0 : undefined },
      signal,
    ),
  login: (sso: SSOConfig) => post<LoginJob>("/setup/aws/login", sso),
  cancelLogin: () => post<{ ok: boolean }>("/setup/aws/login/cancel"),
  logout: () => post<{ ok: boolean }>("/setup/aws/logout"),
  pasteSTS: (credentials: string, name: string) =>
    post<Account>("/setup/aws/sts", { credentials, name }),
  forgetSTS: (accountId: string) =>
    post<{ ok: boolean }>("/setup/aws/sts/forget", { accountId }),
  accounts: (refresh = false, signal?: AbortSignal) =>
    get<{ accounts: Account[] | null; regions: string[] | null }>(
      "/setup/aws/accounts",
      { refresh: refresh ? 1 : undefined },
      signal,
    ),
  saveAccounts: (
    accounts: { id: string; role: string; skip: boolean }[],
    regions: string[],
  ) =>
    post<{ accounts: Account[] | null; regions: string[] | null }>(
      "/setup/aws/accounts",
      { accounts, regions },
    ),
  discover: () => post<{ started: boolean }>("/setup/aws/discover"),
  cancelDiscover: () => post<{ ok: boolean }>("/setup/aws/discover/cancel"),
  inventory: (signal?: AbortSignal) =>
    get<Inventory>("/setup/aws/inventory", {}, signal),
  configure: (clusters: Selection[]) =>
    post<{ configured: Configured[]; kubeconfig: string }>(
      "/setup/aws/configure",
      { clusters },
    ),
  clusters: (signal?: AbortSignal) =>
    get<ClusterList>("/setup/aws/clusters", {}, signal),
  checkClusters: (ids: string[] = []) =>
    post<{ ok: boolean }>("/setup/aws/clusters/check", { ids }),
  addCluster: (c: {
    id?: string;
    accountId?: string;
    region?: string;
    name?: string;
  }) => post<{ ok: boolean }>("/setup/aws/clusters/add", c),
  saveCluster: (c: { id: string; access: string; bastion?: string }) =>
    post<{ ok: boolean }>("/setup/aws/clusters/save", c),
  removeCluster: (id: string) =>
    post<{ ok: boolean }>("/setup/aws/clusters/remove", { id }),
  metricsConfig: (context: string, signal?: AbortSignal) =>
    get<{ context: string; target: string }>(
      "/setup/metrics/config",
      { context },
      signal,
    ),
  setMetricsConfig: (context: string, target: string) =>
    post<{ ok: boolean }>("/setup/metrics/config", { context, target }),
  contexts: (signal?: AbortSignal) =>
    get<{ contexts: ContextInfo[]; active: string }>(
      "/setup/contexts",
      {},
      signal,
    ),
  connect: (context: string) =>
    post<{ context: string }>("/setup/connect", { context }),
};

/**
 * Loads every page's data in the background once a cluster is connected, so
 * the first visit to Overview, Nodes, Namespaces, Pods, Deployments, Events, Root cause,
 * Networking, Security and Clusters is instant. All of it is read-only.
 */
export function prefetchViews(namespace?: string) {
  const ignore = () => {};
  // The cheap, informer-backed views first, then the heavier assessment.
  const quick = [
    warm("/health"),
    warm("/nodes"),
    warm("/pods", { namespace }),
    warm("/deployments", { namespace }),
    warm("/events", { namespace, type: "Warning", limit: 500 }),
    warm("/namespaces"),
  ];
  for (const p of quick) p.catch(ignore);
  Promise.allSettled(quick).then(() => {
    warm("/assess").catch(ignore); // Networking, Security and the Overview card
    warm("/clusters").catch(ignore);
    // Cost data is the heaviest view; asking early means the FinOps pages
    // open from the server's cache.
    warm("/finops").catch(ignore);
  });
}

/** The page of one object in the explorer. */
export function objectPath(
  type: string,
  namespace: string | undefined,
  name: string,
  tab?: "describe" | "yaml" | "logs",
): string {
  const t = encodeURIComponent(type);
  const n = encodeURIComponent(name);
  const base = namespace
    ? `/explore/${t}/${encodeURIComponent(namespace)}/${n}`
    : `/explore/${t}/${n}`;
  return tab && tab !== "describe" ? `${base}?tab=${tab}` : base;
}

export interface LogStreamParams {
  namespace: string;
  pod: string;
  container?: string;
  follow?: boolean;
  previous?: boolean;
  timestamps?: boolean;
  tail?: number;
}

/** URL of the server-sent log stream of a container. */
export function logsURL(p: LogStreamParams): string {
  const qs = new URLSearchParams({ namespace: p.namespace, pod: p.pod });
  if (p.container) qs.set("container", p.container);
  if (p.follow) qs.set("follow", "1");
  if (p.previous) qs.set("previous", "1");
  if (p.timestamps) qs.set("timestamps", "1");
  qs.set("tail", String(p.tail ?? 500));
  return `${BASE}/logs?${qs}`;
}
