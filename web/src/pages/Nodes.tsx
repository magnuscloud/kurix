import { useState } from "react";
import { SearchBox } from "../components/Filters";
import { Empty, Page } from "../components/Page";
import { StatusBadge } from "../components/StatusBadge";
import { api } from "../lib/api";
import { age, matches, memory } from "../lib/format";
import { useApi } from "../lib/useApi";
import { useChanged } from "../lib/useChanged";
import { ResourceLink } from "../components/ResourceLink";

export function Nodes() {
  const [q, setQ] = useState("");
  const { data, error, loading, refreshedAt, reload } = useApi((s) => api.nodes(s), [], 30_000, ["nodes"]);
  const changed = useChanged(data, (n) => n.name, (n) => `${n.status}|${n.conditions.join()}|${n.unschedulable}`);
  const rows = (data ?? []).filter((n) => matches(q, n.name, n.roles.join(","), n.internalIP, n.status));

  return (
    <Page title="Nodes" subtitle="Readiness, pressure conditions and capacity" loading={loading} error={error} refreshedAt={refreshedAt} onRefresh={reload} actions={<SearchBox value={q} onChange={setQ} />}>
      <div className="card">
        {data && rows.length === 0 ? (
          <Empty>No nodes match.</Empty>
        ) : (
          <table>
            <thead>
              <tr>
                <th>Name</th>
                <th>Status</th>
                <th>Roles</th>
                <th>Conditions</th>
                <th className="num">Pods</th>
                <th className="num">CPU</th>
                <th className="num">Memory</th>
                <th>Kubelet</th>
                <th>IP</th>
                <th className="num">Age</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((n) => (
                <tr key={n.name} className={changed.has(n.name) ? "changed" : ""}>
                  <td className="mono"><ResourceLink kind="Node" name={n.name} /></td>
                  <td>
                    <StatusBadge status={n.status} label={n.ready ? (n.unschedulable ? "Ready, cordoned" : "Ready") : "NotReady"} />
                  </td>
                  <td>{n.roles.join(", ")}</td>
                  <td>{n.conditions.length ? n.conditions.map((c) => <StatusBadge key={c} status="Warning" label={c} />) : <span className="muted">None</span>}</td>
                  <td className="num">{n.podCount}</td>
                  <td className="num">{n.cpuAllocatable}</td>
                  <td className="num">{memory(n.memoryAllocatable)}</td>
                  <td>{n.kubeletVersion}</td>
                  <td className="mono">{n.internalIP || "-"}</td>
                  <td className="num">{age(n.createdAt)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </Page>
  );
}
