import { Link } from "react-router-dom";
import { Empty, Page } from "../components/Page";
import { StatusBadge } from "../components/StatusBadge";
import { api, findingTarget, rcaPath, reportURL } from "../lib/api";
import { useApi } from "../lib/useApi";
import { useChanged } from "../lib/useChanged";
import { ResourceLink } from "../components/ResourceLink";

function Stat({
  label,
  value,
  detail,
  tone,
}: {
  label: string;
  value: number | string;
  detail?: string;
  tone?: string;
}) {
  return (
    <div className={`stat ${tone ?? ""}`}>
      <span className="stat-label">{label}</span>
      <span className="stat-value">{value}</span>
      {detail && <span className="stat-detail">{detail}</span>}
    </div>
  );
}

export function Overview() {
  const {
    data: h,
    error,
    loading,
    refreshedAt,
    reload,
  } = useApi((s) => api.health(s), [], 30_000, [
    "nodes",
    "pods",
    "deployments",
    "jobs",
    "volumes",
  ]);
  const changedFindings = useChanged(
    h?.findings,
    (f) => `${f.kind}/${f.name}`,
    (f) => `${f.severity}|${f.message}`,
  );
  const changedNs = useChanged(
    h?.namespaces,
    (n) => n.name,
    (n) => `${n.status}|${n.unhealthyPods}|${n.pods}`,
  );

  return (
    <Page
      title="Cluster health"
      subtitle={h ? `${h.context} · ${h.server}` : undefined}
      loading={loading}
      error={error}
      refreshedAt={refreshedAt}
      onRefresh={reload}
      actions={
        <>
          <a className="btn" href={reportURL("md")} download>
            Export Markdown
          </a>
          <a className="btn" href={reportURL("pdf")} download>
            Export PDF
          </a>
        </>
      }
    >
      {h && (
        <>
          <div className="stats">
            <Stat
              label="Overall"
              value={h.status}
              tone={`tone-${h.status.toLowerCase()}`}
              detail={`${h.findings.length} findings`}
            />
            {h.unreadable?.includes("nodes") ? (
              <Stat
                label="Nodes ready"
                value="—"
                detail="not readable with these credentials"
              />
            ) : (
              <Stat
                label="Nodes ready"
                value={`${h.nodes.ready}/${h.nodes.total}`}
                detail={`${h.nodes.pressure} under pressure · ${h.nodes.cordoned} cordoned`}
                tone={h.nodes.notReady ? "tone-critical" : undefined}
              />
            )}
            <Stat
              label="Pods unhealthy"
              value={h.pods.unhealthy}
              detail={`${h.pods.running} running · ${h.pods.pending} pending · ${h.pods.restarts} restarts`}
              tone={h.pods.unhealthy ? "tone-warning" : undefined}
            />
            <Stat
              label="Deployments available"
              value={`${h.deployments.available}/${h.deployments.total}`}
              detail={`${h.deployments.degraded} degraded · ${h.deployments.unavailable} down`}
              tone={
                h.deployments.unavailable
                  ? "tone-critical"
                  : h.deployments.degraded
                    ? "tone-warning"
                    : undefined
              }
            />
            {h.jobs && h.jobs.total + h.jobs.cronJobs > 0 && (
              <Stat
                label="Jobs failed"
                value={h.jobs.failed}
                detail={`${h.jobs.active} active · ${h.jobs.succeeded} done · ${h.jobs.cronJobs} CronJobs`}
                tone={h.jobs.failed ? "tone-warning" : undefined}
              />
            )}
            {h.volumes && h.volumes.total > 0 && (
              <Stat
                label="Volume claims bound"
                value={`${h.volumes.bound}/${h.volumes.total}`}
                detail={`${h.volumes.pending} pending · ${h.volumes.lost} lost`}
                tone={
                  h.volumes.lost
                    ? "tone-critical"
                    : h.volumes.pending
                      ? "tone-warning"
                      : undefined
                }
              />
            )}
            <Stat
              label="Warning events"
              value={h.warningEvents}
              tone={h.warningEvents ? "tone-warning" : undefined}
            />
          </div>
          {h.unreadable && h.unreadable.length > 0 && (
            <div className="alert" role="note">
              Kurix may not read <strong>{h.unreadable.join(", ")}</strong> with
              these credentials, so they are not assessed.
            </div>
          )}

          <AssessSummary />

          <div className="grid-2">
            <div className="card">
              <h2>Findings</h2>
              {h.findings.length === 0 ? (
                <Empty>No problems detected.</Empty>
              ) : (
                <table>
                  <thead>
                    <tr>
                      <th>Severity</th>
                      <th>Resource</th>
                      <th>Finding</th>
                    </tr>
                  </thead>
                  <tbody>
                    {h.findings.slice(0, 25).map((f, i) => (
                      <tr
                        key={i}
                        className={
                          changedFindings.has(`${f.kind}/${f.name}`)
                            ? "changed"
                            : ""
                        }
                      >
                        <td>
                          <StatusBadge status={f.severity} />
                        </td>
                        <td>
                          <span className="muted">{f.kind}</span> {(() => { const i = f.name.indexOf("/"); return i < 0 ? <ResourceLink kind={f.kind} name={f.name} /> : <ResourceLink kind={f.kind} namespace={f.name.slice(0, i)} name={f.name.slice(i + 1)}>{f.name}</ResourceLink>; })()}
                          {(() => {
                            const t = findingTarget(f);
                            return t ? (
                              <div>
                                <Link className="diag-link" to={rcaPath(t)}>
                                  Find root cause →
                                </Link>
                              </div>
                            ) : null;
                          })()}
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
                    ))}
                  </tbody>
                </table>
              )}
              {h.findings.length > 25 && (
                <p className="muted small">
                  Showing 25 of {h.findings.length}.
                </p>
              )}
            </div>

            <div className="card">
              <h2>Namespaces</h2>
              <table>
                <thead>
                  <tr>
                    <th>Namespace</th>
                    <th>Status</th>
                    <th className="num">Pods</th>
                    <th className="num">Unhealthy</th>
                    <th className="num">Deployments</th>
                  </tr>
                </thead>
                <tbody>
                  {h.namespaces.map((n) => (
                    <tr
                      key={n.name}
                      className={changedNs.has(n.name) ? "changed" : ""}
                    >
                      <td>
                        <Link to={`/pods?ns=${encodeURIComponent(n.name)}`}>
                          {n.name}
                        </Link>
                      </td>
                      <td>
                        <StatusBadge status={n.status} />
                      </td>
                      <td className="num">{n.pods}</td>
                      <td className="num">{n.unhealthyPods}</td>
                      <td className="num">{n.deployments}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        </>
      )}
    </Page>
  );
}

/** The assessment at a glance, linking to the Networking and Security pages. */
function AssessSummary() {
  const info = useApi((s) => api.info(s), [], 60_000);
  const enabled = !!info.data?.assess;
  const { data } = useApi((s) => (enabled ? api.assess(false, s) : Promise.resolve(undefined)), [enabled], 120_000);
  if (!enabled || !data) return null;
  const pages: Record<string, string> = { network: "/network", security: "/security", config: "/security" };
  return (
    <div className="card assess-summary">
      <h2>Assessment</h2>
      <div className="assess-areas">
        {data.areas.map((a) => (
          <Link key={a.area} to={pages[a.area]} className="assess-area">
            <strong>{a.title}</strong>
            <span>
              {a.counts.high > 0 && <StatusBadge status="critical" label={`${a.counts.high} high`} />}
              {a.counts.medium > 0 && <StatusBadge status="warning" label={`${a.counts.medium} medium`} />}
              {a.counts.low > 0 && <StatusBadge status="unknown" label={`${a.counts.low} low`} />}
              {a.counts.high + a.counts.medium + a.counts.low === 0 && <StatusBadge status="healthy" label="all passed" />}
            </span>
            <span className="muted small">
              {a.passed} of {a.checks} checks passed
            </span>
          </Link>
        ))}
      </div>
    </div>
  );
}
