import { useState } from "react";
import { Link, useParams, useSearchParams } from "react-router-dom";
import { MetricCharts } from "../components/MetricCharts";
import { targetOf } from "../lib/metrics";
import { LogViewer } from "../components/LogViewer";
import { Page } from "../components/Page";
import { api, objectPath, rcaPath, DIAGNOSABLE } from "../lib/api";
import { cellTone } from "../lib/explore";
import { age } from "../lib/format";
import { useApi } from "../lib/useApi";
import type { Description } from "../lib/types";

type Tab = "describe" | "yaml" | "logs" | "metrics";

/** Describe, YAML and (for pods) live logs of one object. Read-only. */
export function ResourceDetail() {
  const { type = "", ns, name = "" } = useParams();
  const [params, setParams] = useSearchParams();
  const d = useApi((s) => api.describe(type, ns, name, s), [type, ns, name], 15_000);
  const desc = d.data;
  const isPod = desc?.type.kind === "Pod" && !desc.type.group;
  const mtarget = desc ? targetOf(desc.type.kind, desc.type.group ?? "", ns, name) : undefined;
  const wanted = params.get("tab") as Tab | null;
  const tab: Tab = wanted === "yaml" ? "yaml" : wanted === "metrics" && (mtarget || !desc) ? "metrics" : wanted === "logs" && (isPod || !desc) ? "logs" : "describe";
  const setTab = (t: Tab) => {
    const next = new URLSearchParams(params);
    if (t === "describe") next.delete("tab");
    else next.set("tab", t);
    setParams(next, { replace: true });
  };

  const diagnosable =
    !!desc &&
    !!ns &&
    DIAGNOSABLE.includes(desc.type.kind) &&
    ["", "apps", "batch"].includes(desc.type.group);

  return (
    <Page
      title={name}
      subtitle={`${desc?.type.kind ?? type}${ns ? ` in ${ns}` : ""}${desc?.type.custom ? " · custom resource" : ""}`}
      loading={d.loading}
      error={d.error}
      refreshedAt={d.refreshedAt}
      onRefresh={d.reload}
      actions={
        <>
          <Link className="btn" to={`/explore/${encodeURIComponent(type)}`}>
            ← All {desc?.type.resource ?? type}
          </Link>
          {desc && diagnosable && ns && (
            <Link className="btn btn-primary" to={rcaPath({ kind: desc.type.kind, namespace: ns, name })}>
              Find root cause
            </Link>
          )}
        </>
      }
    >
      <div className="tabs" role="tablist">
        {(["describe", ...(mtarget ? ["metrics"] : []), "yaml", ...(isPod || wanted === "logs" ? ["logs"] : [])] as Tab[]).map((t) => (
          <button key={t} type="button" role="tab" aria-selected={tab === t} className={tab === t ? "active" : ""} onClick={() => setTab(t)}>
            {t === "yaml" ? "YAML" : t[0].toUpperCase() + t.slice(1)}
          </button>
        ))}
      </div>
      {tab === "describe" && desc && <Describe d={desc} />}
      {tab === "metrics" && mtarget && <MetricCharts target={mtarget} />}
      {tab === "yaml" && <YAMLView type={type} ns={ns} name={name} />}
      {tab === "logs" && ns && desc?.containers && (
        <LogViewer namespace={ns} pod={name} containers={desc.containers} initialContainer={params.get("container") ?? undefined} />
      )}
      {tab === "logs" && !desc && !d.error && <p className="muted">Loading containers…</p>}
    </Page>
  );
}

function YAMLView({ type, ns, name }: { type: string; ns?: string; name: string }) {
  const [managed, setManaged] = useState(false);
  const [wrap, setWrap] = useState(false);
  const [find, setFind] = useState("");
  const y = useApi((s) => api.objectYAML(type, ns, name, managed, s), [type, ns, name, managed], 30_000);
  const text = y.data?.yaml ?? "";
  const lines = text.split("\n");
  const f = find.trim().toLowerCase();
  const copy = () => void navigator.clipboard?.writeText(text);
  const download = () => {
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([text], { type: "text/yaml" }));
    a.download = `${name}.yaml`;
    a.click();
    URL.revokeObjectURL(a.href);
  };
  return (
    <div className="card yaml-card">
      <div className="log-controls">
        <label className="field grow">
          <span>Find in YAML</span>
          <input type="search" value={find} placeholder="Highlight text…" onChange={(e) => setFind(e.target.value)} />
        </label>
        <label className="check">
          <input type="checkbox" checked={managed} onChange={(e) => setManaged(e.target.checked)} /> Show managedFields
        </label>
        <label className="check">
          <input type="checkbox" checked={wrap} onChange={(e) => setWrap(e.target.checked)} /> Wrap lines
        </label>
        <button type="button" className="btn btn-small" onClick={copy} disabled={!text}>Copy</button>
        <button type="button" className="btn btn-small" onClick={download} disabled={!text}>Download</button>
      </div>
      {type.startsWith("secrets") && <p className="muted small yaml-note">Secret values are never shown; sizes only.</p>}
      <pre className={`yaml${wrap ? " wrap" : ""}`}>
        {lines.map((l, i) => (
          <div key={i} className={f && l.toLowerCase().includes(f) ? "yaml-hit" : undefined}>
            <span className="ln">{i + 1}</span>
            {l}
          </div>
        ))}
      </pre>
    </div>
  );
}

function Describe({ d }: { d: Description }) {
  const isPod = d.type.kind === "Pod" && !d.type.group;
  return (
    <>
      <div className="grid-2">
        <div className="card">
          <h2>Overview</h2>
          <dl className="kv">
            <dt>Name</dt>
            <dd className="mono">{d.name}</dd>
            {d.namespace && (
              <>
                <dt>Namespace</dt>
                <dd>
                  <Link to={`/namespaces/${encodeURIComponent(d.namespace)}`}>{d.namespace}</Link>
                </dd>
              </>
            )}
            <dt>Kind</dt>
            <dd>
              {d.type.kind} <span className="muted">({d.apiVersion})</span>
            </dd>
            {d.createdAt && (
              <>
                <dt>Created</dt>
                <dd>
                  {new Date(d.createdAt).toLocaleString()} <span className="muted">({age(d.createdAt)} ago)</span>
                </dd>
              </>
            )}
            {d.summary.map((kv) => (
              <Pair key={kv.key} k={kv.key} v={kv.value} />
            ))}
            {d.owners?.map((o) => (
              <Pair key={o.kind + o.name} k={o.controller ? "Controlled by" : "Owner"} v={`${o.kind}/${o.name}`} />
            ))}
          </dl>
        </div>
        {(d.sections ?? []).slice(0, 1).map((s) => (
          <SectionCard key={s.title} title={s.title} rows={s.rows} />
        ))}
      </div>

      {d.containers && d.containers.length > 0 && (
        <div className="card">
          <h2>Containers</h2>
          <table>
            <thead>
              <tr>
                <th>Name</th>
                <th>Image</th>
                <th>State</th>
                <th className="num">Restarts</th>
                <th>Last termination</th>
                <th>Resources</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {d.containers.map((c) => {
                const tone = c.state === "running" ? (c.ready ? "ok" : "warn") : c.state === "terminated" ? (c.reason === "Completed" ? "ok" : "bad") : c.state ? cellTone("Status", c.reason ?? "") || "warn" : "";
                return (
                  <tr key={(c.init ? "i-" : "") + c.name}>
                    <td>
                      {c.name}
                      {c.init && <span className="muted"> (init)</span>}
                    </td>
                    <td className="mono">{c.image}</td>
                    <td className={tone ? `tone-text-${tone}` : ""}>
                      {c.state || "-"}
                      {c.reason ? ` · ${c.reason}` : ""}
                    </td>
                    <td className="num">{c.restarts}</td>
                    <td>{c.lastTermination || "-"}</td>
                    <td className="small">{c.resources || "-"}</td>
                    <td className="row-actions">
                      {isPod && d.namespace && (
                        <>
                          <Link to={`${objectPath(d.type.id, d.namespace, d.name, "logs")}&container=${encodeURIComponent(c.name)}`}>Logs</Link>
                        </>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {d.related && d.related.length > 0 && (
        <div className="card">
          <h2>Pods</h2>
          <table>
            <thead>
              <tr>
                <th>Name</th>
                <th>Status</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {d.related.map((r) => (
                <tr key={r.name}>
                  <td className="mono">
                    <Link to={objectPath(r.typeId, r.namespace, r.name)}>{r.name}</Link>
                  </td>
                  <td className={cellTone("Status", r.status ?? "") ? `tone-text-${cellTone("Status", r.status ?? "")}` : ""}>{r.status || "-"}</td>
                  <td className="row-actions">
                    <Link to={objectPath(r.typeId, r.namespace, r.name, "logs")}>Logs</Link>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {d.conditions && d.conditions.length > 0 && (
        <div className="card">
          <h2>Conditions</h2>
          <table>
            <thead>
              <tr>
                <th>Type</th>
                <th>Status</th>
                <th>Reason</th>
                <th>Message</th>
                <th className="num">Since</th>
              </tr>
            </thead>
            <tbody>
              {d.conditions.map((c) => (
                <tr key={c.type}>
                  <td>{c.type}</td>
                  <td className={`tone-text-${condTone(c.type, c.status)}`}>{c.status}</td>
                  <td>{c.reason || "-"}</td>
                  <td className="msg">{c.message || "-"}</td>
                  <td className="num">{age(c.since)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <div className="grid-2">
        {(d.sections ?? []).slice(1).map((s) => (
          <SectionCard key={s.title} title={s.title} rows={s.rows} />
        ))}
        {d.labels && <SectionCard title="Labels" rows={Object.entries(d.labels).sort().map(([key, value]) => ({ key, value }))} />}
        {d.annotations && <SectionCard title="Annotations" rows={Object.entries(d.annotations).sort().map(([key, value]) => ({ key, value }))} />}
      </div>

      <div className="card">
        <h2>Events</h2>
        {d.eventsError ? (
          <p className="muted small pad">Events could not be read: {d.eventsError}</p>
        ) : d.events.length === 0 ? (
          <p className="muted small pad">No events recorded for this object (Kubernetes keeps them for about an hour).</p>
        ) : (
          <table>
            <thead>
              <tr>
                <th>Type</th>
                <th>Reason</th>
                <th>Message</th>
                <th>From</th>
                <th className="num">Count</th>
                <th className="num">Last seen</th>
              </tr>
            </thead>
            <tbody>
              {d.events.map((e, i) => (
                <tr key={i}>
                  <td className={e.type === "Warning" ? "tone-text-warn" : ""}>{e.type}</td>
                  <td>{e.reason}</td>
                  <td className="msg">{e.message}</td>
                  <td>{e.source || "-"}</td>
                  <td className="num">{e.count || 1}</td>
                  <td className="num">{age(e.lastSeen)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </>
  );
}

function condTone(type: string, status: string): string {
  const negative = /pressure|unavailable|failed|networkunavailable|replicafailure/i.test(type);
  if (status === "Unknown") return "warn";
  return (status === "True") !== negative ? "ok" : "bad";
}

function Pair({ k, v }: { k: string; v: string }) {
  const tone = /^(Phase|Status|State)$/.test(k) ? cellTone("Status", v) : "";
  return (
    <>
      <dt>{k}</dt>
      <dd className={tone ? `tone-text-${tone}` : ""}>{v}</dd>
    </>
  );
}

function SectionCard({ title, rows }: { title: string; rows: { key: string; value: string }[] }) {
  return (
    <div className="card">
      <h2>{title}</h2>
      <dl className="kv">
        {rows.map((r) => (
          <Pair key={r.key} k={r.key} v={r.value} />
        ))}
      </dl>
    </div>
  );
}
