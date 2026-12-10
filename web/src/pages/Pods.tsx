import { Link } from "react-router-dom";
import { Fragment, useState } from "react";
import {
  NamespaceSelect,
  SearchBox,
  useNamespace,
} from "../components/Filters";
import { Empty, Page } from "../components/Page";
import { StatusBadge } from "../components/StatusBadge";
import { api, objectPath, rcaPath } from "../lib/api";
import { age, matches } from "../lib/format";
import { useApi } from "../lib/useApi";
import { useChanged } from "../lib/useChanged";
import { ResourceLink } from "../components/ResourceLink";

export function Pods() {
  const [ns] = useNamespace();
  const [q, setQ] = useState("");
  const [unhealthyOnly, setUnhealthyOnly] = useState(false);
  const [open, setOpen] = useState<string>();
  const { data, error, loading, refreshedAt, reload } = useApi(
    (s) => api.pods(ns, s),
    [ns],
    30_000,
    ["pods"],
  );
  const changed = useChanged(
    data,
    (p) => `${p.namespace}/${p.name}`,
    (p) => `${p.status}|${p.phase}|${p.reason}|${p.ready}|${p.restarts}`,
  );

  const rows = (data ?? []).filter(
    (p) =>
      (!unhealthyOnly || p.status !== "Healthy") &&
      matches(q, p.name, p.namespace, p.reason, p.node, p.owner),
  );

  return (
    <Page
      title="Pods"
      subtitle="Status, restarts and failure reasons"
      loading={loading}
      error={error}
      refreshedAt={refreshedAt}
      onRefresh={reload}
      actions={
        <>
          <NamespaceSelect />
          <SearchBox value={q} onChange={setQ} />
          <label className="check">
            <input
              type="checkbox"
              checked={unhealthyOnly}
              onChange={(e) => setUnhealthyOnly(e.target.checked)}
            />{" "}
            Unhealthy only
          </label>
        </>
      }
    >
      <div className="card">
        {data && rows.length === 0 ? (
          <Empty>No pods match.</Empty>
        ) : (
          <table>
            <thead>
              <tr>
                <th>Namespace</th>
                <th>Name</th>
                <th>Status</th>
                <th>Reason</th>
                <th className="num">Ready</th>
                <th className="num">Restarts</th>
                <th>Node</th>
                <th className="num">Age</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((p) => {
                const key = `${p.namespace}/${p.name}`;
                return (
                  <Fragment key={key}>
                    <tr
                      className={`clickable${changed.has(key) ? " changed" : ""}`}
                      onClick={() => setOpen(open === key ? undefined : key)}
                    >
                      <td>{p.namespace}</td>
                      <td className="mono"><ResourceLink kind="Pod" namespace={p.namespace} name={p.name} /></td>
                      <td>
                        <StatusBadge status={p.status} label={p.phase} />
                      </td>
                      <td title={p.message}>
                        {p.reason || <span className="muted">-</span>}
                      </td>
                      <td className="num">{p.ready}</td>
                      <td className="num">{p.restarts}</td>
                      <td className="mono">{p.node || "-"}</td>
                      <td className="num">{age(p.createdAt)}</td>
                    </tr>
                    {open === key && (
                      <tr className="detail">
                        <td colSpan={8}>
                          <div className="detail-grid">
                            <div>
                              <span className="muted">Owner</span>{" "}
                              {p.owner || "-"}
                            </div>
                            <div>
                              <span className="muted">Pod IP</span>{" "}
                              {p.podIP || "-"}
                            </div>
                            <div>
                              <Link className="btn btn-small" to={objectPath("pods", p.namespace, p.name, "logs")}>
                                Logs
                              </Link>{" "}
                              <Link className="btn btn-small" to={objectPath("pods", p.namespace, p.name)}>
                                Describe
                              </Link>{" "}
                              <Link className="btn btn-small" to={objectPath("pods", p.namespace, p.name, "yaml")}>
                                YAML
                              </Link>
                            </div>
                            {p.status !== "Healthy" && (
                              <div>
                                <Link className="btn btn-small btn-primary" to={rcaPath({ kind: "Pod", namespace: p.namespace, name: p.name })}>
                                  Find root cause
                                </Link>
                              </div>
                            )}
                          </div>
                          <table className="inner">
                            <thead>
                              <tr>
                                <th>Container</th>
                                <th>Image</th>
                                <th>State</th>
                                <th>Reason</th>
                                <th>Last termination</th>
                                <th className="num">Restarts</th>
                              </tr>
                            </thead>
                            <tbody>
                              {p.containers.map((c) => (
                                <tr key={c.name}>
                                  <td>{c.name}</td>
                                  <td className="mono">{c.image}</td>
                                  <td>{c.state || "-"}</td>
                                  <td>{c.reason || "-"}</td>
                                  <td>{c.lastTerminationReason || "-"}</td>
                                  <td className="num">{c.restartCount}</td>
                                </tr>
                              ))}
                            </tbody>
                          </table>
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
    </Page>
  );
}
