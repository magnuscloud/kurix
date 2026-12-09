import { Link } from "react-router-dom";
import { Empty, Page } from "../components/Page";
import { StatusBadge } from "../components/StatusBadge";
import { api } from "../lib/api";
import { useApi } from "../lib/useApi";
import { useChanged } from "../lib/useChanged";

function Stat({ label, value, detail, tone }: { label: string; value: number | string; detail?: string; tone?: string }) {
  return (
    <div className={`stat ${tone ?? ""}`}>
      <span className="stat-label">{label}</span>
      <span className="stat-value">{value}</span>
      {detail && <span className="stat-detail">{detail}</span>}
    </div>
  );
}

export function Overview() {
  const { data: h, error, loading, refreshedAt, reload } = useApi((s) => api.health(s), [], 30_000, ["nodes", "pods", "deployments"]);
  const changedFindings = useChanged(h?.findings, (f) => `${f.kind}/${f.name}`, (f) => `${f.severity}|${f.message}`);
  const changedNs = useChanged(h?.namespaces, (n) => n.name, (n) => `${n.status}|${n.unhealthyPods}|${n.pods}`);

  return (
    <Page title="Cluster health" subtitle={h ? `${h.context} · ${h.server}` : undefined} loading={loading} error={error} refreshedAt={refreshedAt} onRefresh={reload}>
      {h && (
        <>
          <div className="stats">
            <Stat label="Overall" value={h.status} tone={`tone-${h.status.toLowerCase()}`} detail={`${h.findings.length} findings`} />
            <Stat label="Nodes ready" value={`${h.nodes.ready}/${h.nodes.total}`} detail={`${h.nodes.pressure} under pressure · ${h.nodes.cordoned} cordoned`} tone={h.nodes.notReady ? "tone-critical" : undefined} />
            <Stat label="Pods unhealthy" value={h.pods.unhealthy} detail={`${h.pods.running} running · ${h.pods.pending} pending · ${h.pods.restarts} restarts`} tone={h.pods.unhealthy ? "tone-warning" : undefined} />
            <Stat label="Deployments available" value={`${h.deployments.available}/${h.deployments.total}`} detail={`${h.deployments.degraded} degraded · ${h.deployments.unavailable} down`} tone={h.deployments.unavailable ? "tone-critical" : h.deployments.degraded ? "tone-warning" : undefined} />
            <Stat label="Warning events" value={h.warningEvents} tone={h.warningEvents ? "tone-warning" : undefined} />
          </div>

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
                      <tr key={i} className={changedFindings.has(`${f.kind}/${f.name}`) ? "changed" : ""}>
                        <td>
                          <StatusBadge status={f.severity} />
                        </td>
                        <td>
                          <span className="muted">{f.kind}</span> {f.name}
                        </td>
                        <td>{f.message}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
              {h.findings.length > 25 && <p className="muted small">Showing 25 of {h.findings.length}.</p>}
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
                    <tr key={n.name} className={changedNs.has(n.name) ? "changed" : ""}>
                      <td>
                        <Link to={`/pods?ns=${encodeURIComponent(n.name)}`}>{n.name}</Link>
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
