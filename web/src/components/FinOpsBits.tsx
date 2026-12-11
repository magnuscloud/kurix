import type { ReactNode } from "react";
import { NavLink } from "react-router-dom";
import { api, finopsReportURL } from "../lib/api";
import { computeSplit, RISK_TONE, TYPE_LABEL, usd } from "../lib/finops";
import type { FinOpsOpportunity, FinOpsReport } from "../lib/types";
import { useApi } from "../lib/useApi";
import { Page } from "./Page";
import { ResourceLink } from "./ResourceLink";
import { StatusBadge } from "./StatusBadge";

/** The cost report, shared by every FinOps page (one request, kept fresh). */
export function useFinOps() {
  return useApi((s) => api.finops(s), [], 120_000);
}

export const FINOPS_TABS = [
  { to: "/finops", label: "Cost overview", end: true },
  { to: "/finops/namespaces", label: "By namespace" },
  { to: "/finops/nodes", label: "Nodes" },
  { to: "/finops/opportunities", label: "Opportunities" },
  { to: "/finops/pricing", label: "Pricing & settings" },
];

/** Page frame with the FinOps tab bar, export buttons and the estimate notice. */
export function FinOpsPage({
  title,
  subtitle,
  state,
  actions,
  children,
}: {
  title: string;
  subtitle: string;
  state: ReturnType<typeof useFinOps>;
  actions?: ReactNode;
  children: ReactNode;
}) {
  const d = state.data;
  return (
    <Page
      title={title}
      subtitle={subtitle}
      loading={state.loading}
      error={state.error}
      refreshedAt={state.refreshedAt}
      onRefresh={state.reload}
      actions={
        <>
          {actions}
          <a className="btn" href={finopsReportURL("md")} download>
            Markdown
          </a>
          <a className="btn" href={finopsReportURL("pdf")} download>
            PDF
          </a>
        </>
      }
    >
      <div className="tabs" role="tablist">
        {FINOPS_TABS.map((t) => (
          <NavLink key={t.to} to={t.to} end={t.end} className={({ isActive }) => `tab-link${isActive ? " active" : ""}`}>
            {t.label}
          </NavLink>
        ))}
      </div>
      <div className="finops-note" role="note">
        <strong>List-price estimate, not your bill.</strong>{" "}
        {d?.pricing.disclaimer ??
          "Estimates from public list prices and what the cluster requests and uses. Real billing data is a later addition."}
      </div>
      {children}
    </Page>
  );
}

export function Stat({ label, value, detail, tone }: { label: string; value: ReactNode; detail?: ReactNode; tone?: string }) {
  return (
    <div className={`stat ${tone ?? ""}`}>
      <span className="stat-label">{label}</span>
      <span className="stat-value">{value}</span>
      {detail && <span className="stat-detail">{detail}</span>}
    </div>
  );
}

/** Used / requested but idle / unallocated, as one bar with a legend. */
export function SplitBar({ used, idle, unallocated, known }: { used: number; idle: number; unallocated: number; known: boolean }) {
  const total = used + idle + unallocated;
  const s = computeSplit(used, idle, unallocated);
  const seg = (cls: string, w: number, label: string, v: number) =>
    w > 0 ? <div className={`split-seg ${cls}`} style={{ width: `${w}%` }} title={`${label}: ${usd(v)} a month`} /> : null;
  return (
    <div>
      <div className="split-bar" role="img" aria-label="Where compute money goes">
        {known ? seg("seg-used", s.used, "Used", used) : null}
        {seg("seg-idle", s.idle, "Requested but idle", idle)}
        {seg("seg-free", s.unallocated, "Unallocated", unallocated)}
      </div>
      <ul className="split-legend">
        {known && (
          <li>
            <i className="seg-used" /> <strong>Used</strong> {usd(used)} <span className="muted">({total ? Math.round(s.used) : 0}%)</span>
            <div className="muted small">What workloads actually used (average over the usage window).</div>
          </li>
        )}
        <li>
          <i className="seg-idle" /> <strong>Requested but idle</strong> {usd(idle)} <span className="muted">({Math.round(s.idle)}%)</span>
          <div className="muted small">Reserved by pod requests, not used. Fixed by right-sizing.</div>
        </li>
        <li>
          <i className="seg-free" /> <strong>Unallocated</strong> {usd(unallocated)} <span className="muted">({Math.round(s.unallocated)}%)</span>
          <div className="muted small">Node capacity nobody requested. Fixed by fewer or smaller nodes.</div>
        </li>
      </ul>
    </div>
  );
}

export function RiskBadge({ risk }: { risk: FinOpsOpportunity["risk"] }) {
  return <StatusBadge status={RISK_TONE[risk]} label={risk} />;
}

const PRIORITY_TONE = { P1: "critical", P2: "warning", P3: "unknown" } as const;

export function PriorityBadge({ p }: { p: FinOpsOpportunity["priority"] }) {
  return <StatusBadge status={PRIORITY_TONE[p]} label={p} />;
}

export function oppResource(o: FinOpsOpportunity): ReactNode {
  const r = o.resource;
  const text = r.namespace ? `${r.namespace}/${r.name}` : r.name;
  if (r.kind === "NodeGroup" || r.kind === "NodePool") return <span className="mono">{text}</span>;
  return (
    <ResourceLink kind={r.kind} namespace={r.namespace} name={r.name}>
      {text}
    </ResourceLink>
  );
}

/** One opportunity, expanded: why, the numbers, what to do. */
export function OppDetail({ o }: { o: FinOpsOpportunity }) {
  return (
    <div className="finding-detail">
      <div className="muted small">
        {TYPE_LABEL[o.type] ?? o.type} · confidence {o.confidence.toLowerCase()}
      </div>
      <p>{o.message}</p>
      <h4>Evidence</h4>
      <ul className="evidence">
        {o.evidence.map((e, i) => (
          <li key={i} className="mono">
            {e}
          </li>
        ))}
      </ul>
      <h4>Suggested action</h4>
      <p>{o.action}</p>
      {o.command && <pre className="cmd">{o.command}</pre>}
      {o.caveats?.map((c, i) => (
        <p key={i} className="muted small">
          Caveat: {c}
        </p>
      ))}
      <p className="muted small">Kurix is read-only: nothing here was applied. Estimated saving {usd(o.monthlySavings)} a month at list prices.</p>
    </div>
  );
}

export function providerLabel(d: FinOpsReport): string {
  const p = d.provider === "aws" ? "AWS" : d.provider === "azure" ? "Azure" : "Unknown provider";
  return d.region ? `${p} · ${d.region}` : p;
}
