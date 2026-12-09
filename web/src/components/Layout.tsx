import { NavLink, Outlet, useLocation } from "react-router-dom";
import { api } from "../lib/api";
import { LiveProvider, useLive } from "../lib/live";
import { useApi } from "../lib/useApi";
import { ContextSwitcher } from "./ContextSwitcher";
import { NoCluster } from "./NoCluster";
import { StatusBadge } from "./StatusBadge";

const NAV = [
  { to: "/", label: "Overview", end: true },
  { to: "/nodes", label: "Nodes" },
  { to: "/pods", label: "Pods" },
  { to: "/deployments", label: "Deployments" },
  { to: "/events", label: "Events" },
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
            {NAV.map((n) => (
              <NavLink key={n.to} to={n.to + suffix} end={n.end} className={({ isActive }) => (isActive ? "active" : "")}>
                {n.label}
              </NavLink>
            ))}
            {canSetup && (
              <NavLink to="/setup" className={({ isActive }) => `nav-setup${isActive ? " active" : ""}`}>
                Connect AWS
              </NavLink>
            )}
          </nav>
          <div className="sidebar-foot">
            <span className="badge badge-readonly" title="Kurix never modifies the cluster">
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
              <strong>Not connected</strong>
            </div>
          )}
          {connected || onSetup ? <Outlet /> : <NoCluster reason={info.data?.connectionError} canSetup={canSetup} />}
        </div>
      </div>
    </LiveProvider>
  );
}

function Topbar({ canSetup, active }: { canSetup: boolean; active?: string }) {
  const { data } = useApi((s) => api.health(s), [active], 60_000, ["nodes", "pods", "deployments"]);
  return (
    <div className="topbar">
      <span className="muted">Cluster</span>
      {canSetup ? <ContextSwitcher active={active || data?.context} /> : <strong>{data?.context || "…"}</strong>}
      {data?.version && <span className="muted">{data.version}</span>}
      {data && <StatusBadge status={data.status} />}
      <LiveIndicator />
    </div>
  );
}

function LiveIndicator() {
  const { connected } = useLive();
  return connected ? (
    <span className="live" title="Changes in the cluster appear here within about a second">
      <span className="live-dot" /> Live
    </span>
  ) : (
    <span className="live off" title="Live updates unavailable; refreshing every 30 seconds">
      <span className="live-dot" /> Polling
    </span>
  );
}
