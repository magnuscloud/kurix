import { useState } from "react";
import { Link, useParams } from "react-router-dom";
import { Empty, Page } from "../components/Page";
import { StatusBadge } from "../components/StatusBadge";
import { api, reportURL } from "../lib/api";
import { age } from "../lib/format";
import type { Cause, Citation, RCAReport, RCATarget } from "../lib/types";
import { useApi } from "../lib/useApi";
import { ObjectRefLink, ResourceLink } from "../components/ResourceLink";

const SOURCE_LABEL: Record<string, string> = {
  log: "Log",
  "previous-log": "Previous run log",
  event: "Event",
  status: "Status",
  rollout: "Rollout diff",
  related: "Related object",
};

export function RCA() {
  const params = useParams();
  const target: RCATarget = {
    namespace: params.ns ?? "",
    kind: params.kind ?? "",
    name: params.name ?? "",
  };
  const info = useApi((s) => api.info(s), [], 60_000);
  const { data, error, loading, refreshedAt, reload } = useApi(
    (s) => api.rca(target, s),
    [target.namespace, target.kind, target.name],
    0, // a diagnosis reads logs: refresh on request, not on every change
  );

  return (
    <Page
      title={`Root cause: ${target.name}`}
      subtitle={`${target.kind} in ${target.namespace} · evidence-based, read-only`}
      loading={loading}
      error={error}
      refreshedAt={refreshedAt}
      onRefresh={reload}
      actions={
        <>
          <Link className="btn" to="/rca">
            All problems
          </Link>
          <a className="btn" href={reportURL("md", target)} download>
            Markdown
          </a>
          <a className="btn" href={reportURL("pdf", target)} download>
            PDF
          </a>
        </>
      }
    >
      {loading && !data && (
        <div className="card connecting" role="status">
          <span className="spinner" aria-hidden /> Collecting logs, events,
          rollout history and related objects…
        </div>
      )}
      {data && (
        <Report r={data} explain={!!info.data?.explain} target={target} />
      )}
    </Page>
  );
}

function Report({
  r,
  explain,
  target,
}: {
  r: RCAReport;
  explain: boolean;
  target: RCATarget;
}) {
  return (
    <>
      <div
        className={`card verdict verdict-${r.verdict} tone-${r.status.toLowerCase()}`}
      >
        <div className="verdict-head">
          <StatusBadge status={r.status} />
          <strong>{r.summary}</strong>
        </div>
        {r.symptoms.length > 0 && (
          <ul className="symptoms">
            {r.symptoms.map((s) => (
              <li key={s}>{s}</li>
            ))}
          </ul>
        )}
        {explain && <Explain target={target} />}
      </div>

      {r.causes.map((c, i) => (
        <CauseCard key={c.id + i} c={c} n={i + 1} />
      ))}

      {r.verdict === "unknown" && <Unexplained r={r} />}

      <Evidence r={r} />

      <div className="grid-2">
        {r.checked.length > 0 && (
          <div className="card rca-card">
            <h2>What Kurix checked</h2>
            <ul className="checked">
              {r.checked.map((c) => (
                <li key={c}>{c}</li>
              ))}
            </ul>
            <p className="muted small">
              Deterministic rules matched against the evidence below. No AI
              model was used. Secret values are never read; only key names.
            </p>
          </div>
        )}
        {r.notes && r.notes.length > 0 && (
          <div className="card rca-card">
            <h2>Notes</h2>
            <ul>
              {r.notes.map((n) => (
                <li key={n}>{n}</li>
              ))}
            </ul>
          </div>
        )}
      </div>
    </>
  );
}

function Explain({ target }: { target: RCATarget }) {
  const [state, setState] = useState<{
    loading?: boolean;
    text?: string;
    error?: string;
  }>({});
  return (
    <div className="explain">
      <button
        type="button"
        className="btn"
        disabled={state.loading}
        onClick={() => {
          setState({ loading: true });
          api
            .explain(target)
            .then((r) => setState({ text: r.markdown }))
            .catch((e: unknown) =>
              setState({ error: e instanceof Error ? e.message : String(e) }),
            );
        }}
      >
        {state.loading ? "Explaining…" : "Explain this"}
      </button>
      {state.text && <pre className="explain-text">{state.text}</pre>}
      {state.error && <p className="ctx-error">{state.error}</p>}
    </div>
  );
}

function CauseCard({ c, n }: { c: Cause; n: number }) {
  return (
    <div className={`card cause conf-${c.confidence.toLowerCase()}`}>
      <div className="cause-head">
        <span className="cause-n">{n}</span>
        <h2>{c.title}</h2>
        <span
          className={`badge conf conf-${c.confidence.toLowerCase()}`}
          title="How strongly the evidence supports this cause"
        >
          {c.confidence} confidence
        </span>
      </div>
      <p className="muted small">
        {c.category} · rule <span className="mono">{c.id}</span>
      </p>
      <p>{c.explanation}</p>
      {c.citations && c.citations.length > 0 && (
        <>
          <h3>Evidence</h3>
          <ul className="citations">
            {c.citations.map((cit, i) => (
              <CitationItem key={i} c={cit} />
            ))}
          </ul>
        </>
      )}
      {c.fixes && c.fixes.length > 0 && (
        <>
          <h3>
            Suggested fixes{" "}
            <span className="muted small">not applied; Kurix is read-only</span>
          </h3>
          <ol className="fixes">
            {c.fixes.map((f, i) => (
              <li key={i}>
                <strong>{f.title}</strong>
                {f.detail && <span className="muted"> {f.detail}</span>}
                {f.command && <Command text={f.command} />}
              </li>
            ))}
          </ol>
        </>
      )}
    </div>
  );
}

function CitationItem({ c }: { c: Citation }) {
  return (
    <li>
      <span className={`src src-${c.source}`}>
        {SOURCE_LABEL[c.source] ?? c.source}
      </span>
      <span className="muted small"> {c.ref}</span>
      <code className="cite">{c.text}</code>
    </li>
  );
}

function Command({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="command">
      <code>{text}</code>
      <button
        type="button"
        className="btn btn-small"
        onClick={() => {
          void navigator.clipboard?.writeText(text).then(() => {
            setCopied(true);
            window.setTimeout(() => setCopied(false), 1500);
          });
        }}
      >
        {copied ? "Copied" : "Copy"}
      </button>
    </div>
  );
}

function Unexplained({ r }: { r: RCAReport }) {
  const lines = r.evidence.pods.flatMap((p) =>
    p.logs.flatMap((l) =>
      l.errorLines.map((e) => ({
        pod: p.pod.name,
        c: l.container,
        prev: l.previous,
        ...e,
      })),
    ),
  );
  const warnings = r.evidence.events.filter((e) => e.type === "Warning");
  return (
    <div className="card rca-card">
      <h2>Unexplained signals</h2>
      <p className="muted">
        No rule matched, so Kurix reports the cause as unknown instead of
        guessing. These are the error lines and warnings it found.
      </p>
      {lines.length === 0 && warnings.length === 0 && (
        <Empty>No error lines or warning events were found.</Empty>
      )}
      {lines.length > 0 && (
        <pre className="log">
          {lines
            .slice(0, 15)
            .map(
              (l) =>
                `${l.pod}/${l.c}${l.prev ? " (prev)" : ""}:${l.n}  ${l.text}`,
            )
            .join("\n")}
        </pre>
      )}
      {warnings.length > 0 && (
        <ul className="evidence">
          {warnings.slice(0, 6).map((e, i) => (
            <li key={i}>
              {e.reason} {e.object}: {e.message}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

type Tab = "rollout" | "logs" | "events" | "related" | "pods";

function Evidence({ r }: { r: RCAReport }) {
  const ev = r.evidence;
  const tabs: { id: Tab; label: string; show: boolean }[] = [
    { id: "logs", label: "Logs", show: ev.pods.some((p) => p.logs.length > 0) },
    { id: "rollout", label: "Rollout", show: !!ev.rollout },
    { id: "events", label: `Events (${ev.events.length})`, show: true },
    { id: "pods", label: `Pods (${ev.pods.length})`, show: ev.pods.length > 0 },
    { id: "related", label: "Related objects", show: true },
  ];
  const visible = tabs.filter((t) => t.show);
  const [tab, setTab] = useState<Tab>(visible[0]?.id ?? "events");
  return (
    <div className="card rca-card">
      <h2>Evidence collected</h2>
      <div className="tabs" role="tablist">
        {visible.map((t) => (
          <button
            key={t.id}
            type="button"
            role="tab"
            aria-selected={tab === t.id}
            className={tab === t.id ? "active" : ""}
            onClick={() => setTab(t.id)}
          >
            {t.label}
          </button>
        ))}
      </div>
      {tab === "logs" && (
        <div className="pad">
          <Logs r={r} />
        </div>
      )}
      {tab === "rollout" && ev.rollout && <RolloutView r={r} />}
      {tab === "events" &&
        (ev.events.length === 0 ? (
          <Empty>No events for this workload.</Empty>
        ) : (
          <table>
            <thead>
              <tr>
                <th>Type</th>
                <th>Reason</th>
                <th>Object</th>
                <th className="num">Count</th>
                <th>Message</th>
                <th className="num">Last seen</th>
              </tr>
            </thead>
            <tbody>
              {ev.events.map((e, i) => (
                <tr key={i}>
                  <td>
                    <StatusBadge
                      status={e.type === "Warning" ? "Warning" : "Healthy"}
                      label={e.type}
                    />
                  </td>
                  <td>{e.reason}</td>
                  <td className="mono"><ObjectRefLink object={e.object} namespace={e.namespace} /></td>
                  <td className="num">{e.count}</td>
                  <td>{e.message}</td>
                  <td className="num">{age(e.lastSeen)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        ))}
      {tab === "pods" && (
        <table>
          <thead>
            <tr>
              <th>Pod</th>
              <th>Status</th>
              <th>Reason</th>
              <th className="num">Restarts</th>
              <th>Node</th>
              <th>Resources</th>
            </tr>
          </thead>
          <tbody>
            {ev.pods.map((p) => (
              <tr key={p.pod.name}>
                <td className="mono"><ResourceLink kind="Pod" namespace={p.pod.namespace} name={p.pod.name} /></td>
                <td>
                  <StatusBadge status={p.pod.status} label={p.pod.phase} />
                </td>
                <td title={p.pod.message}>
                  {p.pod.reason || "-"}
                  {p.pod.message && (
                    <div className="muted small">{p.pod.message}</div>
                  )}
                </td>
                <td className="num">{p.pod.restarts}</td>
                <td className="mono">{p.pod.node || "-"}</td>
                <td className="small">
                  {(p.resources ?? []).map((c) => (
                    <div key={c.container}>
                      {c.container}: req {c.cpuRequest ?? "-"} cpu /{" "}
                      {c.memoryRequest ?? "-"} mem · limit{" "}
                      {c.memoryLimit ?? "-"} mem
                    </div>
                  ))}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {tab === "related" && <RelatedView r={r} />}
    </div>
  );
}

function Logs({ r }: { r: RCAReport }) {
  const [tail, setTail] = useState(false);
  return (
    <>
      <label className="check">
        <input
          type="checkbox"
          checked={tail}
          onChange={(e) => setTail(e.target.checked)}
        />{" "}
        Show the last lines too
      </label>
      {r.evidence.pods.flatMap((p) =>
        p.logs.map((l) => (
          <div
            key={`${p.pod.name}/${l.container}/${l.previous}`}
            className="logblock"
          >
            <h3>
              {p.pod.name} / {l.container}{" "}
              <span className="muted small">
                {l.previous
                  ? "previous run (the one that crashed)"
                  : "current run"}{" "}
                · {l.lines} lines read · {l.errorLines.length} error lines
              </span>
            </h3>
            {l.error && <p className="muted small">Not available: {l.error}</p>}
            {l.errorLines.length > 0 && (
              <pre className="log">
                {l.errorLines
                  .map(
                    (e) =>
                      `${String(e.n).padStart(4)}  ${e.text}${e.repeat ? `  (×${e.repeat} more)` : ""}`,
                  )
                  .join("\n")}
              </pre>
            )}
            {!l.error && l.errorLines.length === 0 && (
              <p className="muted small">No error lines.</p>
            )}
            {tail && l.tail.length > 0 && (
              <pre className="log log-tail">{l.tail.join("\n")}</pre>
            )}
          </div>
        )),
      )}
    </>
  );
}

function RolloutView({ r }: { r: RCAReport }) {
  const ro = r.evidence.rollout!;
  return (
    <>
      <table>
        <thead>
          <tr>
            <th>Revision</th>
            <th>ReplicaSet / revision</th>
            <th>Images</th>
            <th className="num">Ready</th>
            <th className="num">Age</th>
          </tr>
        </thead>
        <tbody>
          {ro.history.map((h) => (
            <tr key={h.name}>
              <td>
                {h.number}
                {h.name === ro.current.name && (
                  <span className="badge badge-unknown">current</span>
                )}
              </td>
              <td className="mono">{h.name}</td>
              <td className="mono small">{h.images.join(", ")}</td>
              <td className="num">
                {h.ready}/{h.replicas}
              </td>
              <td className="num">{age(h.createdAt)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {ro.previous && (
        <>
          <h3>
            What changed from revision {ro.previous.number} to{" "}
            {ro.current.number}
          </h3>
          {!ro.changes || ro.changes.length === 0 ? (
            <Empty>No pod template changes.</Empty>
          ) : (
            <table className="diff">
              <thead>
                <tr>
                  <th>Field</th>
                  <th>Container</th>
                  <th>From</th>
                  <th>To</th>
                </tr>
              </thead>
              <tbody>
                {ro.changes.map((c, i) => (
                  <tr key={i}>
                    <td>
                      {c.field}
                      {c.key && <span className="mono"> {c.key}</span>}
                    </td>
                    <td>{c.container || "-"}</td>
                    <td className="mono del">{c.from || "(unset)"}</td>
                    <td className="mono add">{c.to || "(unset)"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          <p className="muted small">
            Secret values are never shown; env vars from Secrets appear as
            references.
          </p>
        </>
      )}
    </>
  );
}

function RelatedView({ r }: { r: RCAReport }) {
  const rel = r.evidence.related;
  const rows: { kind: string; name: string; state: string; bad?: boolean }[] =
    [];
  for (const s of rel.services ?? [])
    rows.push({
      kind: "Service",
      name: `${s.namespace}/${s.name}`,
      state: `ports ${s.ports || "-"} · ${s.ready} ready, ${s.notReady} not ready endpoints`,
      bad: s.ready === 0,
    });
  for (const h of rel.hosts ?? [])
    rows.push({
      kind: "Host in logs",
      name: h.host + (h.port ? `:${h.port}` : ""),
      state: !h.inCluster
        ? "external endpoint"
        : h.exists
          ? `Service ${h.service}, ${h.ready} ready endpoints`
          : "no such Service",
      bad: h.inCluster && (!h.exists || h.ready === 0),
    });
  for (const c of rel.configMaps ?? [])
    rows.push({
      kind: "ConfigMap",
      name: c.name,
      state: c.exists
        ? `keys: ${(c.keys ?? []).join(", ") || "-"}${c.missingKeys?.length ? ` · missing: ${c.missingKeys.join(", ")}` : ""}`
        : "missing",
      bad: !c.exists || !!c.missingKeys?.length,
    });
  for (const s of rel.secrets ?? [])
    rows.push({
      kind: "Secret",
      name: s.name,
      state: !s.exists
        ? "missing"
        : s.readable
          ? `key names: ${(s.keys ?? []).join(", ") || "-"} (values not read)${s.missingKeys?.length ? ` · missing: ${s.missingKeys.join(", ")}` : ""}`
          : "exists (keys not readable)",
      bad: !s.exists || !!s.missingKeys?.length,
    });
  for (const c of rel.claims ?? [])
    rows.push({
      kind: "Volume claim",
      name: c.name,
      state: c.phase + (c.storageClass ? ` (${c.storageClass})` : ""),
      bad: c.phase !== "Bound",
    });
  for (const n of rel.nodes ?? [])
    rows.push({
      kind: "Node",
      name: n.name,
      state:
        (n.ready ? "Ready" : "NotReady") +
        (n.conditions.length ? `, ${n.conditions.join(", ")}` : ""),
      bad: !n.ready || n.conditions.length > 0,
    });
  if (rows.length === 0) return <Empty>No related objects.</Empty>;
  return (
    <table>
      <thead>
        <tr>
          <th>Kind</th>
          <th>Name</th>
          <th>State</th>
        </tr>
      </thead>
      <tbody>
        {rows.map((x, i) => (
          <tr key={i} className={x.bad ? "row-bad" : ""}>
            <td>{x.kind}</td>
            <td className="mono">{x.name}</td>
            <td>{x.state}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
