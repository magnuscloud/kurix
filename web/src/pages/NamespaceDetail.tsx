import { Fragment, useMemo, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { Empty, Page } from "../components/Page";
import { StatusBadge } from "../components/StatusBadge";
import { api, findingTarget, rcaPath } from "../lib/api";
import { age } from "../lib/format";
import type { AssessFinding, NamespaceDetail as Detail } from "../lib/types";
import { useApi } from "../lib/useApi";
import { ConfigTab, NetworkTab, StorageTab, AccessTab, UsageTab } from "./NamespaceTabs";
import { FindingDetail, resourceText, SeverityBadge } from "./Assessment";
import { MetricCharts } from "../components/MetricCharts";
import { ObjectRefLink, ResourceLink } from "../components/ResourceLink";

type Tab = "workloads" | "pods" | "services" | "events" | "quotas" | "config" | "network" | "storage" | "access" | "usage" | "metrics" | "findings";

const isSystem = (n: string) => n.startsWith("kube-") || n.endsWith("-system");

/** One namespace: its objects, and the health, RCA and assessment findings scoped to it. */
export function NamespaceDetail() {
  const { name = "" } = useParams();
  const [tab, setTab] = useState<Tab>("workloads");
  const { data: d, error, loading, refreshedAt, reload } = useApi(
    (s) => api.namespace(name, s),
    [name],
    30_000,
    ["pods", "deployments", "events"],
  );
  const assess = useApi((s) => api.assess(isSystem(name), s), [name], 120_000);
  const found = useMemo(
    () =>
      (assess.data?.findings ?? []).filter(
        (f) => (f.resource.namespace ?? f.workload?.namespace) === name,
      ),
    [assess.data, name],
  );
  const warnings = d?.events.filter((e) => e.type === "Warning").length ?? 0;
  const failing = (d?.findingList ?? []).filter((f) => findingTarget(f));

  return (
    <Page
      title={name}
      subtitle="Namespace detail (read-only)"
      loading={loading}
      error={error}
      refreshedAt={refreshedAt}
      onRefresh={reload}
      actions={
        <Link className="btn" to="/namespaces">
          ← All namespaces
        </Link>
      }
    >
      {d && (
        <>
          <div className="stats">
            <div className="stat">
              <span className="stat-label">Status</span>
              <span className="stat-value">
                <StatusBadge status={d.status} label={d.phase === "Terminating" ? "Terminating" : d.status} />
              </span>
              <span className="stat-detail">Age {age(d.createdAt)}</span>
            </div>
            <Stat label="Pods" value={d.pods} detail={`${d.runningPods} running, ${d.unhealthyPods} unhealthy`} />
            <Stat label="Workloads" value={d.workloads} detail={`${d.unhealthyWorkloads} unhealthy`} />
            <Stat label="Services" value={d.services} />
            <Stat label="Warning events" value={warnings} />
            <Stat
              label="Findings"
              value={d.findingList.length + found.length}
              detail={`${d.findingList.length} health, ${found.length} assessment`}
            />
          </div>
          {d.labels && Object.keys(d.labels).length > 0 && (
            <p className="small">
              <span className="muted">Labels</span>{" "}
              {Object.entries(d.labels).map(([k, v]) => (
                <code key={k} className="chip">
                  {k}={v}
                </code>
              ))}
            </p>
          )}
          {d.unreadable && d.unreadable.length > 0 && (
            <div className="alert">
              Kurix may not read {d.unreadable.join(", ")} here with these credentials; those sections may be empty.
            </div>
          )}

          <div className="tabs" role="tablist">
            {(
              [
                ["workloads", `Workloads (${d.workloads})`],
                ["pods", `Pods (${d.pods})`],
                ["services", `Services (${d.services})`],
                ["events", `Events (${d.events.length})`],
                ["quotas", `Quotas and limits (${d.quotas.length + d.limitRanges.length})`],
                ["usage", "Usage"],
                ["metrics", "Metrics"],
                ["config", "Config and secrets"],
                ["network", "Ingress and policies"],
                ["storage", "Storage"],
                ["access", "Access (RBAC)"],
                ["findings", `Findings (${d.findingList.length + found.length})`],
              ] as [Tab, string][]
            ).map(([k, label]) => (
              <button key={k} type="button" role="tab" aria-selected={tab === k} className={tab === k ? "active" : ""} onClick={() => setTab(k)}>
                {label}
              </button>
            ))}
          </div>

          {tab === "workloads" && <Workloads d={d} />}
          {tab === "pods" && <Pods d={d} />}
          {tab === "services" && <Services d={d} />}
          {tab === "events" && <Events d={d} />}
          {tab === "quotas" && <Quotas d={d} />}
          {tab === "usage" && <UsageTab ns={name} />}
          {tab === "metrics" && <MetricCharts target={{ scope: "namespace", namespace: name }} />}
          {tab === "config" && <ConfigTab ns={name} />}
          {tab === "network" && <NetworkTab ns={name} />}
          {tab === "storage" && <StorageTab ns={name} />}
          {tab === "access" && <AccessTab ns={name} />}
          {tab === "findings" && <Findings d={d} found={found} failing={failing.length} assessError={assess.error} assessLoading={assess.loading && !assess.data} />}
        </>
      )}
    </Page>
  );
}

function Stat({ label, value, detail }: { label: string; value: number | string; detail?: string }) {
  return (
    <div className="stat">
      <span className="stat-label">{label}</span>
      <span className="stat-value">{value}</span>
      {detail && <span className="stat-detail">{detail}</span>}
    </div>
  );
}

function Workloads({ d }: { d: Detail }) {
  if (d.workloadList.length === 0) return <div className="card"><Empty>No workloads in this namespace.</Empty></div>;
  return (
    <div className="card">
      <table>
        <thead>
          <tr>
            <th>Kind</th>
            <th>Name</th>
            <th>Status</th>
            <th className="num">Ready</th>
            <th>Images</th>
            <th className="num">Age</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {d.workloadList.map((w) => (
            <tr key={`${w.kind}/${w.name}`}>
              <td>{w.kind}</td>
              <td className="mono"><ResourceLink kind={w.kind} namespace={d.name} name={w.name} /></td>
              <td title={w.message}>
                <StatusBadge status={w.status} />
                {w.message && <div className="muted small">{w.message}</div>}
              </td>
              <td className="num">{w.ready}</td>
              <td className="mono small">{w.images.join(", ") || "-"}</td>
              <td className="num">{age(w.createdAt)}</td>
              <td>
                {w.status !== "Healthy" && (
                  <Link className="diag-link" to={rcaPath({ kind: w.kind, namespace: d.name, name: w.name })}>
                    Find root cause →
                  </Link>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function Pods({ d }: { d: Detail }) {
  if (d.podList.length === 0) return <div className="card"><Empty>No pods in this namespace.</Empty></div>;
  return (
    <div className="card">
      <table>
        <thead>
          <tr>
            <th>Name</th>
            <th>Status</th>
            <th>Reason</th>
            <th className="num">Ready</th>
            <th className="num">Restarts</th>
            <th>Node</th>
            <th className="num">Age</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {d.podList.map((p) => (
            <tr key={p.name}>
              <td className="mono"><ResourceLink kind="Pod" namespace={d.name} name={p.name} /></td>
              <td>
                <StatusBadge status={p.status} label={p.phase} />
              </td>
              <td title={p.message}>{p.reason || <span className="muted">-</span>}</td>
              <td className="num">{p.ready}</td>
              <td className="num">{p.restarts}</td>
              <td className="mono">{p.node || "-"}</td>
              <td className="num">{age(p.createdAt)}</td>
              <td>
                {p.status !== "Healthy" && (
                  <Link className="diag-link" to={rcaPath({ kind: "Pod", namespace: d.name, name: p.name })}>
                    Find root cause →
                  </Link>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function Services({ d }: { d: Detail }) {
  if (d.serviceList.length === 0) return <div className="card"><Empty>No services in this namespace.</Empty></div>;
  return (
    <div className="card">
      <table>
        <thead>
          <tr>
            <th>Name</th>
            <th>Type</th>
            <th>Cluster IP</th>
            <th>Ports</th>
            <th>Selector</th>
            <th className="num">Endpoints</th>
          </tr>
        </thead>
        <tbody>
          {d.serviceList.map((s) => (
            <tr key={s.name}>
              <td className="mono"><ResourceLink kind="Service" namespace={d.name} name={s.name} /></td>
              <td>{s.type}</td>
              <td className="mono">{s.clusterIP || "-"}</td>
              <td className="mono">{s.ports.join(", ") || "-"}</td>
              <td className="mono small">{s.selector || <span className="muted">none</span>}</td>
              <td className="num">
                {s.readyEndpoints + s.notReadyEndpoints === 0 && s.selector ? (
                  <StatusBadge status="warning" label="none ready" />
                ) : (
                  <>
                    {s.readyEndpoints} ready
                    {s.notReadyEndpoints > 0 && <span className="muted"> / {s.notReadyEndpoints} not ready</span>}
                  </>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function Events({ d }: { d: Detail }) {
  const [warnOnly, setWarnOnly] = useState(false);
  const rows = d.events.filter((e) => !warnOnly || e.type === "Warning");
  return (
    <div className="card">
      <label className="check">
        <input type="checkbox" checked={warnOnly} onChange={(e) => setWarnOnly(e.target.checked)} /> Warnings only
      </label>
      {rows.length === 0 ? (
        <Empty>No events.</Empty>
      ) : (
        <table>
          <thead>
            <tr>
              <th>Type</th>
              <th>Reason</th>
              <th>Object</th>
              <th>Message</th>
              <th className="num">Count</th>
              <th className="num">Last seen</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((e, i) => (
              <tr key={i}>
                <td>
                  <StatusBadge status={e.type === "Warning" ? "warning" : "healthy"} label={e.type} />
                </td>
                <td>{e.reason}</td>
                <td className="mono"><ObjectRefLink object={e.object} namespace={d.name} /></td>
                <td>{e.message}</td>
                <td className="num">{e.count}</td>
                <td className="num">{age(e.lastSeen)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}

function Quotas({ d }: { d: Detail }) {
  return (
    <>
      <div className="card">
        <h2>Resource quotas</h2>
        {d.quotas.length === 0 ? (
          <Empty>No resource quota: this namespace can use as much as the cluster has.</Empty>
        ) : (
          d.quotas.map((q) => (
            <div key={q.name}>
              <h3>
                <ResourceLink kind="ResourceQuota" namespace={d.name} name={q.name} /> <StatusBadge status={q.status} />
              </h3>
              <table>
                <thead>
                  <tr>
                    <th>Resource</th>
                    <th className="num">Used</th>
                    <th className="num">Hard limit</th>
                    <th className="num">Used %</th>
                  </tr>
                </thead>
                <tbody>
                  {q.usage.map((u) => (
                    <tr key={u.resource}>
                      <td className="mono">{u.resource}</td>
                      <td className="num">{u.used}</td>
                      <td className="num">{u.hard}</td>
                      <td className="num">{u.percent < 0 ? "-" : `${u.percent}%`}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ))
        )}
      </div>
      <div className="card">
        <h2>Limit ranges</h2>
        {d.limitRanges.length === 0 ? (
          <Empty>No limit range: containers without limits get no defaults here.</Empty>
        ) : (
          d.limitRanges.map((l) => (
            <Fragment key={l.name}>
              <h3><ResourceLink kind="LimitRange" namespace={d.name} name={l.name} /></h3>
              <table>
                <thead>
                  <tr>
                    <th>Type</th>
                    <th>Default limit</th>
                    <th>Default request</th>
                    <th>Min</th>
                    <th>Max</th>
                  </tr>
                </thead>
                <tbody>
                  {l.limits.map((x, i) => (
                    <tr key={i}>
                      <td>{x.type}</td>
                      <td className="mono">{x.default || "-"}</td>
                      <td className="mono">{x.defaultRequest || "-"}</td>
                      <td className="mono">{x.min || "-"}</td>
                      <td className="mono">{x.max || "-"}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </Fragment>
          ))
        )}
      </div>
    </>
  );
}

function Findings({
  d,
  found,
  failing,
  assessError,
  assessLoading,
}: {
  d: Detail;
  found: AssessFinding[];
  failing: number;
  assessError?: string;
  assessLoading: boolean;
}) {
  const [open, setOpen] = useState<string>();
  return (
    <>
      <div className="card">
        <h2>Health and root cause</h2>
        {d.findingList.length === 0 ? (
          <Empty>No health problems in this namespace.</Empty>
        ) : (
          <>
            {failing > 0 && (
              <p className="muted small">
                Root-cause analysis is available for the failing workloads below.{" "}
                <Link to={`/rca?ns=${encodeURIComponent(d.name)}`}>Open Root cause for this namespace →</Link>
              </p>
            )}
            <table>
              <thead>
                <tr>
                  <th>Severity</th>
                  <th>Resource</th>
                  <th>Finding</th>
                </tr>
              </thead>
              <tbody>
                {d.findingList.map((f, i) => {
                  const t = findingTarget(f);
                  return (
                    <tr key={i}>
                      <td>
                        <StatusBadge status={f.severity} />
                      </td>
                      <td>
                        <span className="muted">{f.kind}</span> <ResourceLink kind={f.kind} namespace={d.name} name={f.name.slice(f.name.indexOf("/") + 1)} />
                        {t && (
                          <div>
                            <Link className="diag-link" to={rcaPath(t)}>
                              Find root cause →
                            </Link>
                          </div>
                        )}
                      </td>
                      <td>
                        {f.message}
                        {f.evidence && f.evidence.length > 0 && (
                          <ul className="evidence">
                            {f.evidence.map((e) => (
                              <li key={e}>{e}</li>
                            ))}
                          </ul>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </>
        )}
      </div>
      <div className="card">
        <h2>Assessment (networking, security, configuration)</h2>
        {assessError ? (
          <Empty>Assessments are not available for this cluster: {assessError}</Empty>
        ) : assessLoading ? (
          <Empty>Running the assessment…</Empty>
        ) : found.length === 0 ? (
          <Empty>No assessment findings in this namespace.</Empty>
        ) : (
          <table>
            <thead>
              <tr>
                <th>Severity</th>
                <th>Area</th>
                <th>Resource</th>
                <th>Finding</th>
              </tr>
            </thead>
            <tbody>
              {found.map((f, i) => {
                const key = `${f.check}|${resourceText(f.resource)}|${i}`;
                return (
                  <Fragment key={key}>
                    <tr className="clickable" onClick={() => setOpen(open === key ? undefined : key)}>
                      <td>
                        <SeverityBadge severity={f.severity} />
                      </td>
                      <td>{f.area}</td>
                      <td className="mono">
                        {f.resource.kind} <ResourceLink kind={f.resource.kind} namespace={f.resource.namespace} name={f.resource.name} />
                      </td>
                      <td>{f.title}</td>
                    </tr>
                    {open === key && (
                      <tr className="detail">
                        <td colSpan={4}>
                          <p>{f.message}</p>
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
    </>
  );
}
