import { Fragment, useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { NamespaceSelect, SearchBox, useNamespace } from "../components/Filters";
import { Empty, Page } from "../components/Page";
import { StatusBadge } from "../components/StatusBadge";
import { api, assessReportURL, DIAGNOSABLE, rcaPath } from "../lib/api";
import { matches } from "../lib/format";
import type { AssessArea, AssessFinding, AssessResource, AssessSeverity, CheckResult } from "../lib/types";
import { useApi } from "../lib/useApi";
import { ResourceLink } from "../components/ResourceLink";

const SEV_TONE: Record<AssessSeverity, string> = { High: "critical", Medium: "warning", Low: "unknown" };
const SEV_RANK: Record<AssessSeverity, number> = { High: 3, Medium: 2, Low: 1 };

export function SeverityBadge({ severity }: { severity: AssessSeverity }) {
  return <StatusBadge status={SEV_TONE[severity]} label={severity} />;
}

export function resourceText(r: AssessResource): string {
  return r.namespace ? `${r.namespace}/${r.name}` : r.name;
}

interface Props {
  title: string;
  subtitle: string;
  /** The areas this page shows, with their tab labels. */
  areas: { area: AssessArea; label: string }[];
}

/** One assessment page: findings with evidence, and the checks behind them. */
export function Assessment({ title, subtitle, areas }: Props) {
  const [ns] = useNamespace();
  const [system, setSystem] = useState(false);
  const [q, setQ] = useState("");
  const [sev, setSev] = useState<AssessSeverity | "">("");
  const [tab, setTab] = useState<AssessArea | "">("");
  const [check, setCheck] = useState("");
  const [open, setOpen] = useState<string>();
  const { data, error, loading, refreshedAt, reload } = useApi((s) => api.assess(system, s), [system], 120_000);

  const inAreas = (a: AssessArea) => areas.some((x) => x.area === a) && (!tab || tab === a);
  const findings = useMemo(
    () =>
      (data?.findings ?? []).filter(
        (f) =>
          inAreas(f.area) &&
          (!sev || f.severity === sev) &&
          (!check || f.check === check) &&
          (!ns || f.resource.namespace === ns || (f.resource.kind === "Namespace" && f.resource.name === ns)) &&
          matches(q, f.title, f.message, f.check, f.resource.kind, resourceText(f.resource), ...f.evidence),
      ),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [data, sev, check, ns, q, tab, areas],
  );
  const checks = (data?.checks ?? []).filter((c) => inAreas(c.area));
  const all = (data?.findings ?? []).filter((f) => inAreas(f.area));
  const count = (s: AssessSeverity) => all.filter((f) => f.severity === s).length;
  const passed = checks.filter((c) => c.failed === 0 && !c.skipped).length;
  const reportArea = tab || (areas.length === 1 ? areas[0].area : undefined);

  return (
    <Page
      title={title}
      subtitle={subtitle}
      loading={loading}
      error={error}
      refreshedAt={refreshedAt}
      onRefresh={reload}
      actions={
        <>
          <NamespaceSelect />
          <label className="field">
            <span>Severity</span>
            <select value={sev} onChange={(e) => setSev(e.target.value as AssessSeverity | "")}>
              <option value="">All</option>
              <option>High</option>
              <option>Medium</option>
              <option>Low</option>
            </select>
          </label>
          <SearchBox value={q} onChange={setQ} placeholder="Resource, check, evidence…" />
          <label className="check" title="Also assess kube-* and *-system namespaces">
            <input type="checkbox" checked={system} onChange={(e) => setSystem(e.target.checked)} /> System namespaces
          </label>
          <a className="btn" href={assessReportURL("md", reportArea, system)} download>
            Markdown
          </a>
          <a className="btn" href={assessReportURL("pdf", reportArea, system)} download>
            PDF
          </a>
        </>
      }
    >
      {areas.length > 1 && (
        <div className="tabs" role="tablist">
          <button type="button" className={tab === "" ? "active" : ""} onClick={() => setTab("")}>
            All
          </button>
          {areas.map((a) => (
            <button key={a.area} type="button" className={tab === a.area ? "active" : ""} onClick={() => setTab(a.area)}>
              {a.label}
            </button>
          ))}
        </div>
      )}
      {data && (
        <>
          <div className="stats">
            <Stat label="High" value={count("High")} tone="tone-critical" detail="fix first" onClick={() => setSev(sev === "High" ? "" : "High")} active={sev === "High"} />
            <Stat label="Medium" value={count("Medium")} tone="tone-warning" onClick={() => setSev(sev === "Medium" ? "" : "Medium")} active={sev === "Medium"} />
            <Stat label="Low" value={count("Low")} tone="tone-unknown" detail="hardening" onClick={() => setSev(sev === "Low" ? "" : "Low")} active={sev === "Low"} />
            <Stat label="Checks passed" value={`${passed} / ${checks.length}`} tone={passed === checks.length ? "tone-healthy" : ""} />
          </div>

          <div className="card">
            <div className="row card-head">
              <h2>
                Findings {findings.length !== all.length && <span className="muted small">({findings.length} of {all.length} shown)</span>}
              </h2>
              {check && (
                <button type="button" className="btn btn-small" onClick={() => setCheck("")}>
                  Show all checks
                </button>
              )}
            </div>
            {findings.length === 0 ? (
              <Empty>{all.length === 0 ? "Every check passed." : "No findings match the filters."}</Empty>
            ) : (
              <table>
                <thead>
                  <tr>
                    <th>Severity</th>
                    <th>Check</th>
                    <th>Resource</th>
                    <th>Finding</th>
                  </tr>
                </thead>
                <tbody>
                  {findings.map((f) => {
                    const k = `${f.check}|${f.resource.kind}|${resourceText(f.resource)}`;
                    const isOpen = open === k;
                    return (
                      <Fragment key={k}>
                        <tr className="clickable" onClick={() => setOpen(isOpen ? undefined : k)} aria-expanded={isOpen}>
                          <td>
                            <SeverityBadge severity={f.severity} />
                          </td>
                          <td className="mono" title={f.title}>
                            {f.check}
                          </td>
                          <td>
                            <span className="muted">{f.resource.kind}</span> <ResourceLink kind={f.resource.kind} namespace={f.resource.namespace} name={f.resource.name}>{resourceText(f.resource)}</ResourceLink>
                          </td>
                          <td>
                            <strong className="finding-title">{f.title}</strong>
                            <div>{f.message}</div>
                          </td>
                        </tr>
                        {isOpen && (
                          <tr className="detail">
                            <td colSpan={4}>
                              <FindingDetail f={f} />
                            </td>
                          </tr>
                        )}
                      </Fragment>
                    );
                  })}
                </tbody>
              </table>
            )}
          </div>

          <ChecksCard checks={checks} onPick={(id) => setCheck(id === check ? "" : id)} picked={check} />

          {(data.notes?.length || data.skippedNamespaces?.length) && (
            <div className="muted small notes">
              {data.skippedNamespaces?.length ? (
                <p>
                  Not assessed for workloads, policies and quotas: {data.skippedNamespaces.join(", ")} (system namespaces; tick "System namespaces" to
                  include them).
                </p>
              ) : null}
              {data.notes?.map((n) => (
                <p key={n}>{n}</p>
              ))}
            </div>
          )}
          <p className="muted small">
            Each finding comes from a deterministic check against the fields and events it cites. No AI model is used, nothing in the cluster is
            changed, and Secret values are never read.
          </p>
        </>
      )}
    </Page>
  );
}

function Stat({
  label,
  value,
  detail,
  tone,
  onClick,
  active,
}: {
  label: string;
  value: number | string;
  detail?: string;
  tone?: string;
  onClick?: () => void;
  active?: boolean;
}) {
  const body = (
    <>
      <span className="stat-label">{label}</span>
      <span className="stat-value">{value}</span>
      {detail && <span className="stat-detail">{detail}</span>}
    </>
  );
  return onClick ? (
    <button type="button" className={`stat stat-button ${tone ?? ""}${active ? " stat-active" : ""}`} onClick={onClick} aria-pressed={active}>
      {body}
    </button>
  ) : (
    <div className={`stat ${tone ?? ""}`}>{body}</div>
  );
}

export function FindingDetail({ f }: { f: AssessFinding }) {
  const w = f.workload ?? (DIAGNOSABLE.includes(f.resource.kind) && f.resource.namespace ? f.resource : undefined);
  return (
    <div className="finding-detail">
      <div className="muted small">
        {f.check}: {f.title}
      </div>
      <h4>Evidence</h4>
      <ul className="evidence">
        {f.evidence.map((e, i) => (
          <li key={i} className="mono">
            {e}
          </li>
        ))}
      </ul>
      {f.fix && (
        <>
          <h4>Suggested fix</h4>
          <p>{f.fix}</p>
        </>
      )}
      {f.command && <pre className="cmd">{f.command}</pre>}
      <p className="muted small">Kurix is read-only: nothing here was applied.</p>
      {w && f.workload && (
        <Link className="btn btn-small btn-primary" to={rcaPath({ namespace: w.namespace!, kind: w.kind, name: w.name })}>
          Find root cause of {w.kind} {w.name}
        </Link>
      )}
    </div>
  );
}

function ChecksCard({ checks, onPick, picked }: { checks: CheckResult[]; onPick: (id: string) => void; picked: string }) {
  const sorted = [...checks].sort((a, b) => {
    const fa = a.failed > 0 ? 1 : 0;
    const fb = b.failed > 0 ? 1 : 0;
    if (fa !== fb) return fb - fa;
    if (fa && SEV_RANK[a.severity] !== SEV_RANK[b.severity]) return SEV_RANK[b.severity] - SEV_RANK[a.severity];
    return a.id.localeCompare(b.id);
  });
  return (
    <details className="card checks">
      <summary>
        <h2>What Kurix checks ({checks.length})</h2>
      </summary>
      <table>
        <thead>
          <tr>
            <th>Check</th>
            <th>Looks for</th>
            <th>Why it matters</th>
            <th>Result</th>
          </tr>
        </thead>
        <tbody>
          {sorted.map((c) => (
            <tr key={c.id} className={picked === c.id ? "picked" : ""}>
              <td className="mono">{c.id}</td>
              <td>{c.title}</td>
              <td className="muted small">{c.why}</td>
              <td>
                {c.skipped ? (
                  <StatusBadge status="unknown" label="Skipped" />
                ) : c.failed === 0 ? (
                  <StatusBadge status="healthy" label="Passed" />
                ) : (
                  <button type="button" className="linkish" onClick={() => onPick(c.id)} title="Show only these findings">
                    <SeverityBadge severity={c.severity} /> {c.failed} found
                  </button>
                )}
                {c.skipped && <div className="muted small">{c.skipped}</div>}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </details>
  );
}
