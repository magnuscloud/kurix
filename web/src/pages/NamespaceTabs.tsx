import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import { Empty } from "../components/Page";
import { StatusBadge } from "../components/StatusBadge";
import { api, objectPath } from "../lib/api";
import { age } from "../lib/format";
import type { ConfigItem } from "../lib/types";
import { useApi } from "../lib/useApi";
import { ResourceLink } from "../components/ResourceLink";

// Each tab loads its own data when it opens (not with the namespace), so the
// namespace itself appears quickly even over a slow tunnel. All read-only.

function Loaded<T>({
  state,
  children,
}: {
  state: { data: T | undefined; error: string | undefined; loading: boolean };
  children: (d: T) => ReactNode;
}) {
  if (state.error && !state.data) return <div className="alert" role="alert">Could not load this tab: {state.error}</div>;
  if (!state.data) return <div className="card"><Empty>Loading…</Empty></div>;
  return <>{children(state.data)}</>;
}

function Unreadable({ list }: { list?: string[] }) {
  if (!list?.length) return null;
  return <div className="alert">Kurix may not read {list.join(", ")} with these credentials.</div>;
}

function pods(names: string[], ns: string) {
  return names.map((n, i) => (
    <span key={n}>
      {i > 0 && ", "}
      <ResourceLink kind="Pod" namespace={ns} name={n} />
    </span>
  ));
}

const bytesText = (n: number) => (n < 1024 ? `${n} B` : n < 1048576 ? `${(n / 1024).toFixed(1)} KiB` : `${(n / 1048576).toFixed(1)} MiB`);
const MiB = (n: number) => (n ? `${(n / 1048576).toFixed(0)} MiB` : "-");
const cpuText = (m: number) => (m ? `${m}m` : "-");

function ItemTable({ items, type, ns, secret }: { items: ConfigItem[]; type: string; ns: string; secret?: boolean }) {
  if (items.length === 0) return <Empty>None.</Empty>;
  return (
    <table>
      <thead>
        <tr>
          <th>Name</th>
          {secret && <th>Type</th>}
          <th>Keys</th>
          <th className="num">Size</th>
          <th>Used by</th>
          <th className="num">Age</th>
        </tr>
      </thead>
      <tbody>
        {items.map((c) => (
          <tr key={c.name}>
            <td className="mono">
              <Link to={objectPath(type, ns, c.name)}>{c.name}</Link>
              {c.immutable && <span className="muted small"> (immutable)</span>}
            </td>
            {secret && <td className="small">{c.type}</td>}
            <td className="mono small">{c.keys.join(", ") || "-"}</td>
            <td className="num">{bytesText(c.bytes)}</td>
            <td className="small">
              {c.usedBy.length === 0 ? <span className="muted">not referenced by any pod</span> : c.usedBy.length <= 3 ? pods(c.usedBy, ns) : `${c.usedBy.length} pods`}
            </td>
            <td className="num">{age(c.createdAt)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

export function ConfigTab({ ns }: { ns: string }) {
  const st = useApi((s) => api.nsConfig(ns, s), [ns], 120_000);
  return (
    <Loaded state={st}>
      {(d) => (
        <>
          <Unreadable list={d.unreadable} />
          <div className="card">
            <h2>ConfigMaps ({d.configMaps.length})</h2>
            <ItemTable items={d.configMaps} type="configmaps" ns={ns} />
          </div>
          <div className="card">
            <h2>Secrets ({d.secrets.length})</h2>
            <p className="muted small">Names, keys and sizes only. Kurix never shows secret values.</p>
            <ItemTable items={d.secrets} type="secrets" ns={ns} secret />
          </div>
        </>
      )}
    </Loaded>
  );
}

export function NetworkTab({ ns }: { ns: string }) {
  const st = useApi((s) => api.nsNetwork(ns, s), [ns], 120_000);
  return (
    <Loaded state={st}>
      {(d) => (
        <>
          <Unreadable list={d.unreadable} />
          <div className="card">
            <h2>Ingresses ({d.ingresses.length})</h2>
            {d.ingresses.length === 0 ? (
              <Empty>No ingresses.</Empty>
            ) : (
              <table>
                <thead>
                  <tr>
                    <th>Name</th>
                    <th>Class</th>
                    <th>Routes</th>
                    <th>TLS</th>
                    <th>Address</th>
                  </tr>
                </thead>
                <tbody>
                  {d.ingresses.map((g) => (
                    <tr key={g.name}>
                      <td className="mono">
                        <Link to={objectPath("ingresses.networking.k8s.io", ns, g.name)}>{g.name}</Link>
                        {g.warnings?.map((w) => (
                          <div key={w} className="small">
                            <StatusBadge status="warning" label="!" /> {w}
                          </div>
                        ))}
                      </td>
                      <td>{g.class || "-"}</td>
                      <td className="mono small">
                        {g.rules.map((r) => (
                          <div key={r}>{r}</div>
                        ))}
                      </td>
                      <td className="mono small">{g.tls.join(", ") || <span className="muted">none</span>}</td>
                      <td className="mono small">{g.address.join(", ") || "-"}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
          <div className="card">
            <h2>Network policies ({d.policies.length})</h2>
            {d.policies.length === 0 ? (
              <Empty>No network policies: all pod traffic in this namespace is allowed.</Empty>
            ) : (
              <table>
                <thead>
                  <tr>
                    <th>Name</th>
                    <th>Applies to</th>
                    <th>Types</th>
                    <th className="num">Ingress rules</th>
                    <th className="num">Egress rules</th>
                  </tr>
                </thead>
                <tbody>
                  {d.policies.map((p) => (
                    <tr key={p.name}>
                      <td className="mono"><ResourceLink kind="NetworkPolicy" namespace={ns} name={p.name} /></td>
                      <td className="mono small">{p.podSelector}</td>
                      <td>{p.types.join(", ") || "-"}</td>
                      <td className="num">{p.ingressRules}</td>
                      <td className="num">{p.egressRules}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        </>
      )}
    </Loaded>
  );
}

export function StorageTab({ ns }: { ns: string }) {
  const st = useApi((s) => api.nsStorage(ns, s), [ns], 120_000);
  return (
    <Loaded state={st}>
      {(d) => (
        <>
          <Unreadable list={d.unreadable} />
          <div className="card">
            <h2>Persistent volume claims ({d.claims.length})</h2>
            {d.claims.length === 0 ? (
              <Empty>No persistent volume claims.</Empty>
            ) : (
              <table>
                <thead>
                  <tr>
                    <th>Name</th>
                    <th>Status</th>
                    <th>Class</th>
                    <th className="num">Size</th>
                    <th>Access</th>
                    <th>Volume</th>
                    <th>Source</th>
                    <th>Used by</th>
                  </tr>
                </thead>
                <tbody>
                  {d.claims.map((c) => (
                    <tr key={c.name}>
                      <td className="mono">
                        <Link to={objectPath("persistentvolumeclaims", ns, c.name)}>{c.name}</Link>
                      </td>
                      <td>
                        <StatusBadge status={c.status} label={c.phase} />
                      </td>
                      <td>{c.storageClass || "-"}</td>
                      <td className="num">{c.capacity || c.requested || "-"}</td>
                      <td className="small">{c.accessModes.join(", ")}</td>
                      <td className="mono small">
                        {c.volume ? <Link to={objectPath("persistentvolumes", undefined, c.volume)}>{c.volume}</Link> : "-"}
                        {c.reclaimPolicy && <div className="muted">reclaim: {c.reclaimPolicy}</div>}
                      </td>
                      <td className="small">{c.source || "-"}</td>
                      <td className="small">{c.usedBy.length ? pods(c.usedBy, ns) : <span className="muted">not mounted</span>}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        </>
      )}
    </Loaded>
  );
}

export function AccessTab({ ns }: { ns: string }) {
  const st = useApi((s) => api.nsAccess(ns, s), [ns], 120_000);
  return (
    <Loaded state={st}>
      {(d) => (
        <>
          <Unreadable list={d.unreadable} />
          <div className="card">
            <h2>Who can act in this namespace ({d.bindings.length} bindings)</h2>
            <p className="muted small">
              RoleBindings in this namespace, plus ClusterRoleBindings that also reach it (marked "cluster").
            </p>
            {d.bindings.length === 0 ? (
              <Empty>No bindings.</Empty>
            ) : (
              <table>
                <thead>
                  <tr>
                    <th>Scope</th>
                    <th>Binding</th>
                    <th>Role</th>
                    <th>Subjects</th>
                  </tr>
                </thead>
                <tbody>
                  {d.bindings.map((b) => (
                    <tr key={`${b.scope}/${b.name}`}>
                      <td>
                        <StatusBadge status={b.scope === "cluster" ? "warning" : "healthy"} label={b.scope === "cluster" ? "cluster" : "namespace"} />
                      </td>
                      <td className="mono"><ResourceLink kind={b.scope === "cluster" ? "ClusterRoleBinding" : "RoleBinding"} namespace={ns} name={b.name} /></td>
                      <td className="mono">{b.role}</td>
                      <td className="small">
                        {b.subjects.map((s) => (
                          <div key={s}>{s}</div>
                        ))}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
          <div className="card">
            <h2>Service accounts ({d.serviceAccounts.length})</h2>
            <p className="mono small">{d.serviceAccounts.length ? d.serviceAccounts.map((a, i) => <span key={a}>{i > 0 && ", "}<ResourceLink kind="ServiceAccount" namespace={ns} name={a} /></span>) : "none"}</p>
          </div>
        </>
      )}
    </Loaded>
  );
}

export function UsageTab({ ns }: { ns: string }) {
  const st = useApi((s) => api.nsUsage(ns, s), [ns], 30_000);
  return (
    <Loaded state={st}>
      {(d) =>
        !d.available ? (
          <div className="card">
            <Empty>{d.reason}</Empty>
          </div>
        ) : (
          <div className="card">
            <h2>
              Live usage: {cpuText(d.totalCpuMilli)} CPU, {MiB(d.totalMemBytes)} memory
            </h2>
            <p className="muted small">From metrics-server, per container, against what each container requested and may use.</p>
            {d.rows.length === 0 ? (
              <Empty>No running pods report usage.</Empty>
            ) : (
              <table>
                <thead>
                  <tr>
                    <th>Pod / container</th>
                    <th className="num">CPU</th>
                    <th className="num">CPU request</th>
                    <th className="num">CPU limit</th>
                    <th className="num">Memory</th>
                    <th className="num">Mem request</th>
                    <th className="num">Mem limit</th>
                    <th>Notes</th>
                  </tr>
                </thead>
                <tbody>
                  {d.rows.map((r) => (
                    <tr key={`${r.pod}/${r.container}`}>
                      <td className="mono">
                        <ResourceLink kind="Pod" namespace={ns} name={r.pod} />
                        <span className="muted"> / {r.container}</span>
                      </td>
                      <td className="num">{cpuText(r.cpuMilli)}</td>
                      <td className="num">{cpuText(r.cpuRequestMilli)}</td>
                      <td className="num">{cpuText(r.cpuLimitMilli)}</td>
                      <td className="num">{MiB(r.memBytes)}</td>
                      <td className="num">{MiB(r.memRequestBytes)}</td>
                      <td className="num">{MiB(r.memLimitBytes)}</td>
                      <td className="small">
                        {r.notes.map((n) => (
                          <div key={n}>{n}</div>
                        ))}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        )
      }
    </Loaded>
  );
}
