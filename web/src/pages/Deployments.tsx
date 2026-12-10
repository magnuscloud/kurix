import { Link } from "react-router-dom";
import { useState } from "react";
import { NamespaceSelect, SearchBox, useNamespace } from "../components/Filters";
import { Empty, Page } from "../components/Page";
import { StatusBadge } from "../components/StatusBadge";
import { api, rcaPath } from "../lib/api";
import { age, matches } from "../lib/format";
import { useApi } from "../lib/useApi";
import { useChanged } from "../lib/useChanged";
import { ResourceLink } from "../components/ResourceLink";

export function Deployments() {
  const [ns] = useNamespace();
  const [q, setQ] = useState("");
  const { data, error, loading, refreshedAt, reload } = useApi((s) => api.deployments(ns, s), [ns], 30_000, ["deployments"]);
  const changed = useChanged(data, (d) => `${d.namespace}/${d.name}`, (d) => `${d.status}|${d.ready}|${d.available}|${d.upToDate}|${d.desired}`);
  const rows = (data ?? []).filter((d) => matches(q, d.name, d.namespace, d.images.join(" ")));

  return (
    <Page
      title="Deployments"
      subtitle="Replica availability and rollout state"
      loading={loading}
      error={error}
      refreshedAt={refreshedAt}
      onRefresh={reload}
      actions={
        <>
          <NamespaceSelect />
          <SearchBox value={q} onChange={setQ} />
        </>
      }
    >
      <div className="card">
        {data && rows.length === 0 ? (
          <Empty>No deployments match.</Empty>
        ) : (
          <table>
            <thead>
              <tr>
                <th>Namespace</th>
                <th>Name</th>
                <th>Status</th>
                <th className="num">Ready</th>
                <th className="num">Up-to-date</th>
                <th className="num">Available</th>
                <th>Images</th>
                <th>Message</th>
                <th className="num">Age</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((d) => (
                <tr key={`${d.namespace}/${d.name}`} className={changed.has(`${d.namespace}/${d.name}`) ? "changed" : ""}>
                  <td>{d.namespace}</td>
                  <td className="mono"><ResourceLink kind="Deployment" namespace={d.namespace} name={d.name} /></td>
                  <td>
                    <StatusBadge status={d.status} />
                  </td>
                  <td className="num">
                    {d.ready}/{d.desired}
                  </td>
                  <td className="num">{d.upToDate}</td>
                  <td className="num">{d.available}</td>
                  <td className="mono small">{d.images.join(", ")}</td>
                  <td className="small">
                    {d.message || <span className="muted">-</span>}
                    {d.status !== "Healthy" && (
                      <div>
                        <Link className="diag-link" to={rcaPath({ kind: "Deployment", namespace: d.namespace, name: d.name })}>
                          Find root cause →
                        </Link>
                      </div>
                    )}
                  </td>
                  <td className="num">{age(d.createdAt)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </Page>
  );
}
