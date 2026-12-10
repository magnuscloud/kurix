import { useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { SearchBox } from "../components/Filters";
import { Empty, Page } from "../components/Page";
import { StatusBadge } from "../components/StatusBadge";
import { api } from "../lib/api";
import { age, matches } from "../lib/format";
import { useApi } from "../lib/useApi";
import { useChanged } from "../lib/useChanged";

/** Every namespace of the connected cluster; click one for its detail. */
export function Namespaces() {
  const navigate = useNavigate();
  const [q, setQ] = useState("");
  const [problemsOnly, setProblemsOnly] = useState(false);
  const [showSystem, setShowSystem] = useState(true);
  const { data, error, loading, refreshedAt, reload } = useApi(
    (s) => api.namespaces(s),
    [],
    30_000,
    ["pods", "deployments", "events"],
  );
  // Assessment findings per namespace: the report is shared with the
  // Networking and Security pages (and prefetched), so this costs nothing
  // extra. A cluster without assessments simply shows no column data.
  const assess = useApi((s) => api.assess(false, s), [], 120_000);
  const perNs = useMemo(() => {
    const m = new Map<string, { high: number; other: number }>();
    for (const f of assess.data?.findings ?? []) {
      const ns = f.resource.namespace ?? f.workload?.namespace;
      if (!ns) continue;
      const c = m.get(ns) ?? { high: 0, other: 0 };
      if (f.severity === "High") c.high++;
      else c.other++;
      m.set(ns, c);
    }
    return m;
  }, [assess.data]);

  const changed = useChanged(
    data,
    (n) => n.name,
    (n) => `${n.status}|${n.pods}|${n.unhealthyPods}|${n.workloads}|${n.findings}`,
  );
  const isSystem = (n: string) => n === "kube-system" || n.startsWith("kube-") || n.endsWith("-system");
  const rows = (data ?? []).filter(
    (n) =>
      (!problemsOnly || n.status !== "Healthy" || n.findings > 0) &&
      (showSystem || !isSystem(n.name)) &&
      matches(q, n.name, n.phase),
  );

  return (
    <Page
      title="Namespaces"
      subtitle="Every namespace in this cluster. Select one to see its workloads, pods, services, events, quotas and findings."
      loading={loading}
      error={error}
      refreshedAt={refreshedAt}
      onRefresh={reload}
      actions={
        <>
          <SearchBox value={q} onChange={setQ} />
          <label className="check">
            <input type="checkbox" checked={problemsOnly} onChange={(e) => setProblemsOnly(e.target.checked)} /> With problems only
          </label>
          <label className="check">
            <input type="checkbox" checked={showSystem} onChange={(e) => setShowSystem(e.target.checked)} /> System namespaces
          </label>
        </>
      }
    >
      <div className="card">
        {data && rows.length === 0 ? (
          <Empty>No namespaces match.</Empty>
        ) : (
          <table>
            <thead>
              <tr>
                <th>Namespace</th>
                <th>Status</th>
                <th className="num">Pods</th>
                <th className="num">Workloads</th>
                <th className="num">Services</th>
                <th className="num">Warnings</th>
                <th className="num">Health findings</th>
                <th className="num">Assessment findings</th>
                <th className="num">Age</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((n) => {
                const a = perNs.get(n.name);
                return (
                  <tr
                    key={n.name}
                    className={`clickable${changed.has(n.name) ? " changed" : ""}`}
                    tabIndex={0}
                    onClick={() => navigate(`/namespaces/${encodeURIComponent(n.name)}`)}
                    onKeyDown={(e) => e.key === "Enter" && navigate(`/namespaces/${encodeURIComponent(n.name)}`)}
                  >
                    <td className="mono">{n.name}</td>
                    <td>
                      <StatusBadge status={n.status} label={n.phase === "Terminating" ? "Terminating" : n.status} />
                    </td>
                    <td className="num" title={`${n.runningPods} running`}>
                      {n.pods}
                      {n.unhealthyPods > 0 && <span className="muted"> ({n.unhealthyPods} unhealthy)</span>}
                    </td>
                    <td className="num">
                      {n.workloads}
                      {n.unhealthyWorkloads > 0 && <span className="muted"> ({n.unhealthyWorkloads} unhealthy)</span>}
                    </td>
                    <td className="num">{n.services}</td>
                    <td className="num">{n.warningEvents || <span className="muted">-</span>}</td>
                    <td className="num">{n.findings || <span className="muted">-</span>}</td>
                    <td className="num">
                      {a ? (
                        <>
                          {a.high > 0 && <StatusBadge status="critical" label={`${a.high} high`} />}{" "}
                          {a.other > 0 && <span>{a.other} other</span>}
                        </>
                      ) : (
                        <span className="muted">{assess.data ? "-" : "…"}</span>
                      )}
                    </td>
                    <td className="num">{age(n.createdAt)}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
    </Page>
  );
}
