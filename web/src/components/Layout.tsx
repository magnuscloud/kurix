import { NavLink, Outlet, useLocation } from "react-router-dom";
import { useEffect, useState, useSyncExternalStore } from "react";
import { api, getCachedAt, prefetchViews, subscribeCached } from "../lib/api";
import { LiveProvider, useLive } from "../lib/live";
import { useApi } from "../lib/useApi";
import { ContextSwitcher } from "./ContextSwitcher";
import { NoCluster } from "./NoCluster";
import { StatusBadge } from "./StatusBadge";
import type { ClusterHealth } from "../lib/types";

const ignore = () => {};
// Warm a view's data when the pointer reaches its link, so the page is
// ready by the time the click lands.
const NAV: {
  to: string;
  label: string;
  end?: boolean;
  prefetch: (ns?: string) => void;
  /** Shown only when the engine offers it (see /api/v1/info). */
  needs?: "assess" | "clusters" | "namespaces" | "explore" | "finops";
  group: string;
  /** Problem count taken from the health summary already loaded. */
  count?: (h: ClusterHealth) => number;
}[] = [
  {
    to: "/",
    group: "Cluster",
    label: "Overview",
    end: true,
    prefetch: () => void api.health().catch(ignore),
  },
  {
    to: "/namespaces",
    group: "Cluster",
    count: (h) =>
      h.namespaces.filter(
        (n) => n.unhealthyPods > 0 || n.unavailableDeployments > 0,
      ).length,
    label: "Namespaces",
    needs: "namespaces",
    prefetch: () => void api.namespaces().catch(ignore),
  },
  {
    to: "/nodes",
    group: "Cluster",
    count: (h) => h.nodes.notReady + h.nodes.pressure,
    label: "Nodes",
    prefetch: () => void api.nodes().catch(ignore),
  },
  {
    to: "/pods",
    group: "Workloads",
    count: (h) => h.pods.unhealthy,
    label: "Pods",
    prefetch: (ns) => void api.pods(ns).catch(ignore),
  },
  {
    to: "/deployments",
    group: "Workloads",
    count: (h) => h.deployments.degraded + h.deployments.unavailable,
    label: "Deployments",
    prefetch: (ns) => void api.deployments(ns).catch(ignore),
  },
  {
    to: "/events",
    group: "Workloads",
    count: (h) => h.warningEvents,
    label: "Events",
    prefetch: () => {},
  },
  {
    to: "/explore",
    group: "Workloads",
    label: "Explorer",
    needs: "explore",
    prefetch: () => void api.exploreTypes().catch(ignore),
  },
  {
    to: "/rca",
    group: "Diagnose",
    count: (h) => h.findings.length,
    label: "Root cause",
    prefetch: () => void api.health().catch(ignore),
  },
  {
    to: "/network",
    group: "Diagnose",
    label: "Networking",
    needs: "assess",
    prefetch: () => void api.assess().catch(ignore),
  },
  {
    to: "/security",
    group: "Diagnose",
    label: "Security",
    needs: "assess",
    prefetch: () => void api.assess().catch(ignore),
  },
  {
    to: "/finops",
    group: "FinOps",
    label: "Cost overview",
    end: true,
    needs: "finops",
    prefetch: () => void api.finops().catch(ignore),
  },
  {
    to: "/finops/namespaces",
    group: "FinOps",
    label: "By namespace",
    needs: "finops",
    prefetch: () => void api.finops().catch(ignore),
  },
  {
    to: "/finops/nodes",
    group: "FinOps",
    label: "Nodes",
    needs: "finops",
    prefetch: () => void api.finops().catch(ignore),
  },
  {
    to: "/finops/opportunities",
    group: "FinOps",
    label: "Opportunities",
    needs: "finops",
    prefetch: () => void api.finops().catch(ignore),
  },
  {
    to: "/finops/pricing",
    group: "FinOps",
    label: "Pricing",
    needs: "finops",
    prefetch: () => void api.finops().catch(ignore),
  },
  {
    to: "/clusters",
    group: "Manage",
    label: "Clusters",
    needs: "clusters",
    prefetch: () => void api.clusters().catch(ignore),
  },
];

export function Layout() {
  const info = useApi((s) => api.info(s), [], 30_000);
  const connected = info.data?.connected !== false;
  const liveEnabled = !!info.data?.connected && !!info.data?.live;
  const { search, pathname } = useLocation();
  const canSetup = !!info.data?.setup;
  const onSetup = pathname.startsWith("/setup");
  // Keep the namespace filter when moving between views.
  const ns = new URLSearchParams(search).get("ns");
  const suffix = ns ? `?ns=${encodeURIComponent(ns)}` : "";
  const ready = !!info.data?.connected;
  const connecting = info.data?.connecting;
  // While a cluster (or its SSM tunnel) is opening, check every second so
  // the views appear the moment it is ready.
  const reloadInfo = info.reload;
  useEffect(() => {
    if (!connecting) return;
    const id = window.setInterval(reloadInfo, 1000);
    return () => window.clearInterval(id);
  }, [connecting, reloadInfo]);
  const context = info.data?.context;
  const { data: health } = useApi((s) => api.health(s), [context], 60_000, [
    "nodes",
    "pods",
    "deployments",
  ]);
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>(() => {
    try {
      return JSON.parse(localStorage.getItem("kurix.navCollapsed") || "{}");
    } catch {
      return {};
    }
  });
  const toggle = (name: string) =>
    setCollapsed((c) => {
      const next = { ...c, [name]: !c[name] };
      try {
        localStorage.setItem("kurix.navCollapsed", JSON.stringify(next));
      } catch {
        /* storage unavailable */
      }
      return next;
    });
  const visible = NAV.filter((n) => !n.needs || info.data?.[n.needs]);
  const groups = [
    ...["Cluster", "Workloads", "Diagnose", "FinOps", "Manage"].map((name) => ({
      name,
      items: visible.filter((n) => n.group === name),
    })),
  ];
  const manage = groups.find((g) => g.name === "Manage")!;
  if (canSetup)
    manage.items = [
      ...manage.items,
      {
        to: "/setup",
        label: "Connect AWS",
        group: "Manage",
        prefetch: () => {},
      },
    ];

  // Once a cluster is connected, load the main views in the background.
  useEffect(() => {
    if (!ready) return;
    const id = window.setTimeout(() => prefetchViews(ns ?? undefined), 300);
    return () => window.clearTimeout(id);
  }, [ready, context, ns]);

  // Before the cluster connects, saved data from the last run can fill the
  // pages (the server serves it from disk).
  const [hasSaved, setHasSaved] = useState(false);
  useEffect(() => {
    if (connected) return;
    let alive = true;
    const probe = () =>
      api
        .health()
        .then(() => alive && setHasSaved(!!getCachedAt()))
        .catch(() => alive && setHasSaved(false));
    probe();
    const id = window.setInterval(probe, 2000);
    return () => {
      alive = false;
      window.clearInterval(id);
    };
  }, [connected]);

  return (
    <LiveProvider enabled={liveEnabled}>
      <div className="shell">
        <aside className="sidebar">
          <div className="brand">
            <img src="/favicon.svg?v=hexk" alt="" width={30} height={30} />
            <div>
              <strong>Kurix</strong>
              <span>Intelligent Kubernetes Operations</span>
            </div>
          </div>
          <nav>
            {groups.map((g) => {
              const closed = !!collapsed[g.name];
              const total = g.items.reduce(
                (a, n) => a + (n.count && health ? n.count(health) : 0),
                0,
              );
              return (
                <div className="nav-group" key={g.name}>
                  <button
                    type="button"
                    className="nav-group-head"
                    aria-expanded={!closed}
                    onClick={() => toggle(g.name)}
                  >
                    <span className={`chev${closed ? " closed" : ""}`}>▾</span>
                    {g.name}
                    {closed && total > 0 && (
                      <span className="nav-count">{total}</span>
                    )}
                  </button>
                  {!closed &&
                    g.items.map((n) => {
                      const c = n.count && health ? n.count(health) : 0;
                      return (
                        <NavLink
                          key={n.to}
                          to={n.to + suffix}
                          end={n.end}
                          onMouseEnter={() =>
                            ready && n.prefetch(ns ?? undefined)
                          }
                          onFocus={() => ready && n.prefetch(ns ?? undefined)}
                          className={({ isActive }) =>
                            isActive ? "active" : ""
                          }
                        >
                          {n.label}
                          {c > 0 && <span className="nav-count">{c}</span>}
                        </NavLink>
                      );
                    })}
                </div>
              );
            })}
          </nav>
          <div className="sidebar-foot">
            <span
              className="badge badge-readonly"
              title="Kurix never modifies the cluster"
            >
              Read-only mode
            </span>
          </div>
        </aside>
        <div className="main">
          {connected ? (
            <Topbar canSetup={canSetup} active={info.data?.context} />
          ) : (
            <div className="topbar">
              <span className="muted">Cluster</span>
              {canSetup && <ContextSwitcher />}
              <strong>
                {connecting ? `Connecting to ${connecting}…` : "Not connected"}
              </strong>
            </div>
          )}
          <SavedDataBanner />
          {connected || onSetup || hasSaved ? (
            <Outlet />
          ) : connecting ? (
            <section className="page">
              <div className="card connecting" role="status">
                <span className="spinner" aria-hidden /> Connecting to{" "}
                <strong>{connecting}</strong>… Private clusters open an SSM
                tunnel through their bastion host first, which takes a few
                seconds.
              </div>
            </section>
          ) : (
            <NoCluster
              reason={info.data?.connectionError}
              canSetup={canSetup}
            />
          )}
        </div>
      </div>
    </LiveProvider>
  );
}

function Topbar({ canSetup, active }: { canSetup: boolean; active?: string }) {
  const { data } = useApi((s) => api.health(s), [active], 60_000, [
    "nodes",
    "pods",
    "deployments",
  ]);
  return (
    <div className="topbar">
      <span className="muted">Cluster</span>
      {canSetup ? (
        <ContextSwitcher active={active || data?.context} />
      ) : (
        <strong>{data?.context || "…"}</strong>
      )}
      {data?.version && <span className="muted">{data.version}</span>}
      {data && <StatusBadge status={data.status} />}
      <LiveIndicator />
    </div>
  );
}

function LiveIndicator() {
  const { connected } = useLive();
  return connected ? (
    <span
      className="live"
      title="Changes in the cluster appear here within about a second"
    >
      <span className="live-dot" /> Live
    </span>
  ) : (
    <span
      className="live off"
      title="Live updates unavailable; refreshing every 30 seconds"
    >
      <span className="live-dot" /> Polling
    </span>
  );
}

function ago(iso: string): string {
  const s = Math.max(
    0,
    Math.round((Date.now() - new Date(iso).getTime()) / 1000),
  );
  if (s < 90) return `${s} s ago`;
  if (s < 5400) return `${Math.round(s / 60)} min ago`;
  if (s < 129600) return `${Math.round(s / 3600)} h ago`;
  return `${Math.round(s / 86400)} days ago`;
}

/** Says when the saved data on screen was taken, while live data loads. */
function SavedDataBanner() {
  const at = useSyncExternalStore(subscribeCached, getCachedAt);
  if (!at) return null;
  return (
    <div className="saved-banner" role="status">
      <span className="spinner" aria-hidden /> Showing data saved {ago(at)}.
      Refreshing from the cluster…
    </div>
  );
}
