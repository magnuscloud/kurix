import { useState } from "react";
import { NamespaceSelect, SearchBox, useNamespace } from "../components/Filters";
import { Empty, Page } from "../components/Page";
import { StatusBadge } from "../components/StatusBadge";
import { api } from "../lib/api";
import { age, matches } from "../lib/format";
import { useApi } from "../lib/useApi";
import { useChanged } from "../lib/useChanged";
import { ObjectRefLink } from "../components/ResourceLink";

export function Events() {
  const [ns] = useNamespace();
  const [q, setQ] = useState("");
  const [warningsOnly, setWarningsOnly] = useState(true);
  const { data, error, loading, refreshedAt, reload } = useApi(
    (s) => api.events({ namespace: ns, warningsOnly, limit: 500 }, s),
    [ns, warningsOnly],
    30_000,
    ["events"],
  );
  const evKey = (e: { namespace: string; reason: string; object: string }) => `${e.namespace}|${e.reason}|${e.object}`;
  const changed = useChanged(data, evKey, (e) => `${e.count}|${e.lastSeen}`);
  const rows = (data ?? []).filter((e) => matches(q, e.reason, e.object, e.message, e.namespace));

  return (
    <Page
      title="Events"
      subtitle="Most recent first (up to 500)"
      loading={loading}
      error={error}
      refreshedAt={refreshedAt}
      onRefresh={reload}
      actions={
        <>
          <NamespaceSelect />
          <SearchBox value={q} onChange={setQ} />
          <label className="check">
            <input type="checkbox" checked={warningsOnly} onChange={(e) => setWarningsOnly(e.target.checked)} /> Warnings only
          </label>
        </>
      }
    >
      <div className="card">
        {data && rows.length === 0 ? (
          <Empty>No events match.</Empty>
        ) : (
          <table>
            <thead>
              <tr>
                <th className="num">Last seen</th>
                <th>Type</th>
                <th>Namespace</th>
                <th>Reason</th>
                <th>Object</th>
                <th className="num">Count</th>
                <th>Message</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((e, i) => (
                <tr key={i} className={changed.has(evKey(e)) ? "changed" : ""}>
                  <td className="num">{age(e.lastSeen)}</td>
                  <td>
                    <StatusBadge status={e.type === "Warning" ? "Warning" : "Healthy"} label={e.type} />
                  </td>
                  <td>{e.namespace || "-"}</td>
                  <td>{e.reason}</td>
                  <td className="mono"><ObjectRefLink object={e.object} namespace={e.namespace} /></td>
                  <td className="num">{e.count}</td>
                  <td className="msg">{e.message}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </Page>
  );
}
