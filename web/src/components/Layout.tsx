import { NavLink, Outlet, useLocation } from "react-router-dom";
import { api } from "../lib/api";
import { useApi } from "../lib/useApi";
import { StatusBadge } from "./StatusBadge";

const NAV = [
  { to: "/", label: "Overview", end: true },
  { to: "/nodes", label: "Nodes" },
  { to: "/pods", label: "Pods" },
  { to: "/deployments", label: "Deployments" },
  { to: "/events", label: "Events" },
];

export function Layout() {
  const { data } = useApi((s) => api.health(s), [], 60_000);
  const { search } = useLocation();
  // Keep the namespace filter when moving between views.
  const ns = new URLSearchParams(search).get("ns");
  const suffix = ns ? `?ns=${encodeURIComponent(ns)}` : "";

  return (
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
        </nav>
        <div className="sidebar-foot">
          <span className="badge badge-readonly" title="Phase 1 never modifies the cluster">
            Read-only mode
          </span>
        </div>
      </aside>
      <div className="main">
        <div className="topbar">
          <span className="muted">Cluster</span>
          <strong>{data?.context || "…"}</strong>
          {data?.version && <span className="muted">{data.version}</span>}
          {data && <StatusBadge status={data.status} />}
        </div>
        <Outlet />
      </div>
    </div>
  );
}
