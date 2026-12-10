import { NavLink, Outlet, useLocation } from "react-router-dom";
import { useEffect } from "react";
import { api, prefetchViews } from "../lib/api";
import { LiveProvider, useLive } from "../lib/live";
import { useApi } from "../lib/useApi";
import { ContextSwitcher } from "./ContextSwitcher";
import { NoCluster } from "./NoCluster";
import { StatusBadge } from "./StatusBadge";

const ignore = () => {};
// Warm a view's data when the pointer reaches its link, so the page is
// ready by the time the click lands.
const NAV: {
  to: string;
  label: string;
  end?: boolean;
  prefetch: (ns?: string) => void;
  /** Shown only when the engine offers it (see /api/v1/info). */
  needs?: "assess" | "clusters" | "namespaces";
}[] = [
  {
    to: "/",
    label: "Overview",
    end: true,
    prefetch: () => void api.health().catch(ignore),
  },
  {
    to: "/namespaces",
    label: "Namespaces",
    needs: "namespaces",
    prefetch: () => void api.namespaces().catch(ignore),
  },
  {
    to: "/nodes",
    label: "Nodes",
    prefetch: () => void api.nodes().catch(ignore),
  },
  {
    to: "/pods",
    label: "Pods",
    prefetch: (ns) => void api.pods(ns).catch(ignore),
  },
  {
    to: "/deployments",
    label: "Deployments",
    prefetch: (ns) => void api.deployments(ns).catch(ignore),
  },
  { to: "/events", label: "Events", prefetch: () => {} },
  {
    to: "/rca",
    label: "Root cause",
    prefetch: () => void api.health().catch(ignore),
  },
  {
    to: "/network",
    label: "Networking",
    needs: "assess",
    prefetch: () => void api.assess().catch(ignore),
  },
  {
    to: "/security",
    label: "Security",
    needs: "assess",
    prefetch: () => void api.assess().catch(ignore),
  },
  {
    to: "/clusters",
    label: "Clusters",
    needs: "clusters",
    prefetch: () => void api.clusters().catch(ignore),
  },
];

export function Layout() {
  const info = useApi((s) => api.info(s), [], 15_000);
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

  // Once a cluster is connected, load the main views in the background.
  useEffect(() => {
    if (!ready) return;
    const id = window.setTimeout(() => prefetchViews(ns ?? undefined), 300);
    return () => window.clearTimeout(id);
  }, [ready, context, ns]);

  return (
    <LiveProvider enabled={liveEnabled}>
      <div className="shell">
        <aside className="sidebar">
          <div className="brand">
            <img src="/favicon.svg" alt="" width={28} height={28} />
            <div>
              <strong>Kurix</strong>
              <span>Intelligent Kubernetes Operations</span>
            </div>
          </div>
          <nav>
            {NAV.filter((n) => !n.needs || info.data?.[n.needs]).map((n) => (
              <NavLink
                key={n.to}
                to={n.to + suffix}
                end={n.end}
                onMouseEnter={() => ready && n.prefetch(ns ?? undefined)}
                onFocus={() => ready && n.prefetch(ns ?? undefined)}
                className={({ isActive }) => (isActive ? "active" : "")}
              >
                {n.label}
              </NavLink>
            ))}
            {canSetup && (
              <NavLink
                to="/setup"
                className={({ isActive }) =>
                  `nav-setup${isActive ? " active" : ""}`
                }
              >
                Connect AWS
              </NavLink>
            )}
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
          {connected || onSetup ? (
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
