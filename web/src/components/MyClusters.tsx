import { Fragment, type ReactNode, useEffect, useState } from "react";
import { age } from "../lib/format";
import { clearShared, setup } from "../lib/api";
import { bastionLabel, looksLikeRegion } from "../lib/setup";
import type { Access, Account, FleetCluster, SavedCluster } from "../lib/types";
import { StatusBadge } from "./StatusBadge";
import { useApi } from "../lib/useApi";

function ErrorLine({ error }: { error?: string }) {
  if (!error) return null;
  return (
    <div className="alert" role="alert">
      {error}
    </div>
  );
}

// ---- My clusters -----------------------------------------------------------

/**
 * The person's saved list of EKS clusters, kept across sign-ins. Each row
 * shows whether Kurix can connect (checked after every sign-in), and clusters
 * can be added by name or removed. Nothing changes in AWS or the clusters.
 */
export function MyClusters({
  signedIn,
  inventoryTick,
  fleet,
  renderDetail,
}: {
  signedIn: boolean;
  inventoryTick: number;
  /** Health and findings per context; adds those columns to the table. */
  fleet?: FleetCluster[];
  renderDetail?: (c: FleetCluster) => ReactNode;
}) {
  const [open, setOpen] = useState<string>();
  const list = useApi((s) => setup.clusters(s), [inventoryTick], 0);
  const saved = list.data?.saved ?? [];
  const available = list.data?.available ?? [];
  const fleetBy = new Map((fleet ?? []).map((f) => [f.context, f]));
  const savedContexts = new Set(saved.map((c) => c.context));
  const others = (fleet ?? []).filter((f) => !savedContexts.has(f.context));
  const cols = fleet ? 8 : 4;
  const checking = saved.some((c) => c.check?.state === "checking");
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState<string>();

  useEffect(() => {
    const id = window.setInterval(list.reload, checking ? 1500 : 30_000);
    return () => window.clearInterval(id);
  }, [checking, list.reload]);

  // Check once when the page opens signed in and nothing was checked yet.
  const [autoChecked, setAutoChecked] = useState(false);
  useEffect(() => {
    if (!signedIn || autoChecked || !list.data) return;
    setAutoChecked(true);
    if (list.data.saved.some((c) => !c.check)) {
      setup.checkClusters().then(list.reload, () => {});
    }
  }, [signedIn, autoChecked, list.data, list]);

  const run = async (key: string, fn: () => Promise<unknown>) => {
    setError(undefined);
    setBusy(key);
    try {
      await fn();
      list.reload();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(undefined);
    }
  };
  const connect = (context: string) =>
    run("connect:" + context, async () => {
      await setup.connect(context);
      window.location.assign("/");
    });

  return (
    <div className="card step my-clusters">
      <div className="step-head">
        <h2>Your clusters</h2>
        <button
          type="button"
          className="btn"
          disabled={!signedIn || checking || saved.length === 0}
          onClick={() => run("check", () => setup.checkClusters())}
        >
          {checking ? "Connecting…" : "Reconnect all"}
        </button>
      </div>
      <p className="muted small">
        The clusters Kurix keeps for you. They stay here between sign-ins, and
        Kurix opens a connection to every one of them after you sign in, in
        parallel, and keeps it open, so picking a cluster is instant. Private
        clusters connect through an SSM tunnel on their bastion host.
      </p>
      {saved.length === 0 && others.length === 0 ? (
        <p className="muted">
          No clusters yet. They appear here after a scan, or add one below.
        </p>
      ) : (
        <table>
          <thead>
            <tr>
              <th>Cluster</th>
              <th>Connection</th>
              <th>Access</th>
              {fleet && (
                <>
                  <th>Health</th>
                  <th>Findings</th>
                  <th>Assessment (H / M / L)</th>
                  <th>Scanned</th>
                </>
              )}
              <th />
            </tr>
          </thead>
          <tbody>
            {saved.map((c) => {
              const f = fleetBy.get(c.context);
              return (
                <Fragment key={c.id}>
                  <SavedRow
                    c={c}
                    f={f}
                    showFleet={!!fleet}
                    signedIn={signedIn}
                    busy={busy}
                    isOpen={open === c.context}
                    onToggle={() =>
                      setOpen(open === c.context ? undefined : c.context)
                    }
                    onConnect={() => connect(c.context)}
                    onCheck={() =>
                      run("check:" + c.id, () => setup.checkClusters([c.id]))
                    }
                    onRemove={() =>
                      run("remove:" + c.id, () => setup.removeCluster(c.id))
                    }
                    onChanged={list.reload}
                  />
                  {open === c.context && f && renderDetail && (
                    <tr className="detail">
                      <td colSpan={cols + 1}>{renderDetail(f)}</td>
                    </tr>
                  )}
                </Fragment>
              );
            })}
            {others.map((f) => (
              <Fragment key={f.context}>
                <tr>
                  <td>
                    <strong>{f.context}</strong>
                    <div className="muted small">From your kubeconfig</div>
                  </td>
                  <td className="muted">-</td>
                  <td className="muted">-</td>
                  <FleetCells f={f} />
                  <td className="row-actions">
                    {f.active ? (
                      <span className="badge badge-healthy">In use</span>
                    ) : f.switchable ? (
                      <button
                        type="button"
                        className="btn btn-primary"
                        disabled={!!busy}
                        onClick={() => connect(f.context)}
                      >
                        {busy === "connect:" + f.context
                          ? "Connecting…"
                          : "Open"}
                      </button>
                    ) : null}
                  </td>
                </tr>
              </Fragment>
            ))}
          </tbody>
        </table>
      )}
      <ErrorLine error={error ?? list.error} />
      <AddCluster
        available={available}
        signedIn={signedIn}
        busy={busy}
        onAdd={(c) => run("add", () => setup.addCluster(c))}
      />
    </div>
  );
}

function statusOf(
  c: SavedCluster,
  signedIn: boolean,
): { label: string; cls: string; detail?: string } {
  const k = c.check;
  if (k?.state === "checking")
    return { label: "Connecting…", cls: "badge-warning" };
  if (k?.state === "ok")
    return {
      label: "Connected",
      cls: "badge-healthy",
      detail: k.tookMs ? `${(k.tookMs / 1000).toFixed(1)} s` : undefined,
    };
  if (k?.state === "failed")
    return {
      label: "Cannot connect",
      cls: "badge-critical",
      detail: k.message,
    };
  if (!signedIn) return { label: "Sign in to check", cls: "badge-warning" };
  return { label: "Not checked", cls: "badge-warning" };
}

function FleetCells({ f }: { f?: FleetCluster }) {
  if (!f || !f.scanned)
    return (
      <>
        <td className="muted">Not scanned</td>
        <td className="muted">-</td>
        <td className="muted">-</td>
        <td className="muted">-</td>
      </>
    );
  const reachable = !!f.status;
  return (
    <>
      <td>
        {reachable ? (
          <>
            <StatusBadge status={f.status!} />
            <div className="muted small">
              {f.nodes.ready}/{f.nodes.total} nodes · {f.pods.total} pods
              {f.pods.unhealthy ? ` (${f.pods.unhealthy} unhealthy)` : ""}
            </div>
          </>
        ) : (
          <StatusBadge status="critical" label="Unreachable" />
        )}
      </td>
      <td>
        {reachable ? (
          <>
            {f.critical > 0 && (
              <StatusBadge status="critical" label={`${f.critical} critical`} />
            )}
            {f.warning > 0 && (
              <StatusBadge status="warning" label={`${f.warning} warning`} />
            )}
            {f.critical + f.warning === 0 && (
              <span className="muted">none</span>
            )}
          </>
        ) : (
          "-"
        )}
      </td>
      <td>
        {reachable ? (
          <span className="hml">
            <span className={f.assessment.high ? "sev-high" : "muted"}>
              {f.assessment.high}
            </span>{" "}
            /{" "}
            <span className={f.assessment.medium ? "sev-medium" : "muted"}>
              {f.assessment.medium}
            </span>{" "}
            / <span className="muted">{f.assessment.low}</span>
          </span>
        ) : (
          "-"
        )}
      </td>
      <td className="muted small">
        {f.scannedAt ? `${age(f.scannedAt)} ago` : "-"}
      </td>
    </>
  );
}

function SavedRow({
  c,
  f,
  showFleet,
  signedIn,
  busy,
  isOpen,
  onToggle,
  onConnect,
  onCheck,
  onRemove,
  onChanged,
}: {
  c: SavedCluster;
  f?: FleetCluster;
  showFleet: boolean;
  signedIn: boolean;
  busy?: string;
  isOpen: boolean;
  onToggle: () => void;
  onConnect: () => void;
  onCheck: () => void;
  onRemove: () => void;
  onChanged: () => void;
}) {
  const st = statusOf(c, signedIn);
  const [editing, setEditing] = useState(false);
  const [wanted, setWanted] = useState<Access>(c.access);
  useEffect(() => {
    if (!editing) setWanted(c.access);
  }, [editing, c.access]);
  return (
    <>
      <tr>
        <td>
          {showFleet ? (
            <button
              type="button"
              className="link-button"
              aria-expanded={isOpen}
              onClick={onToggle}
            >
              <strong>{c.name}</strong>
            </button>
          ) : (
            <strong>{c.name}</strong>
          )}
          <div className="muted small">
            {[c.accountName || c.accountId, c.region, c.version]
              .filter(Boolean)
              .join(" · ")}
          </div>
        </td>
        <td>
          <span className={`badge ${st.cls}`}>{st.label}</span>
          {st.detail && <div className="muted small">{st.detail}</div>}
        </td>
        <td>
          <select
            aria-label={`Access for ${c.name}`}
            value={editing ? wanted : c.access}
            disabled={!!busy}
            onChange={(e) => {
              setWanted(e.target.value as Access);
              setEditing(true);
            }}
          >
            <option value="direct">Direct</option>
            <option value="ssm">SSM tunnel</option>
          </select>
          {c.access === "ssm" && c.bastion && (
            <div className="muted small">
              via{" "}
              {c.bastionName ? `${c.bastionName} (${c.bastion})` : c.bastion}
            </div>
          )}
        </td>
        {showFleet && <FleetCells f={f} />}
        <td className="row-actions">
          <button
            type="button"
            className="btn btn-primary"
            disabled={!!busy || !signedIn}
            onClick={onConnect}
          >
            {busy === "connect:" + c.context ? "Connecting…" : "Connect"}
          </button>{" "}
          <button
            type="button"
            className="btn"
            disabled={!!busy || !signedIn || c.check?.state === "checking"}
            onClick={onCheck}
          >
            Reconnect
          </button>{" "}
          <button
            type="button"
            className="btn"
            disabled={!!busy}
            onClick={() => setEditing((e) => !e)}
          >
            Configure
          </button>{" "}
          <button
            type="button"
            className="btn"
            disabled={!!busy}
            title="Takes it off this list. Nothing changes in AWS."
            onClick={() => {
              if (
                window.confirm(
                  `Remove ${c.name} from your list? Nothing changes in AWS.`,
                )
              )
                onRemove();
            }}
          >
            Remove
          </button>
        </td>
      </tr>
      {editing && (
        <tr className="edit-row">
          <td colSpan={showFleet ? 8 : 4}>
            <ClusterConfig
              c={c}
              initialAccess={wanted}
              onDone={() => {
                setEditing(false);
                onChanged();
              }}
            />
          </td>
        </tr>
      )}
    </>
  );
}

function AddCluster({
  available,
  signedIn,
  busy,
  onAdd,
}: {
  available: SavedCluster[];
  signedIn: boolean;
  busy?: string;
  onAdd: (c: {
    id?: string;
    accountId?: string;
    region?: string;
    name?: string;
  }) => void;
}) {
  const accounts = useApi((s) => setup.accounts(false, s), [signedIn], 0);
  const list: Account[] = (accounts.data?.accounts ?? []).filter(
    (a) => !a.skip,
  );
  const [accountId, setAccountId] = useState("");
  const [region, setRegion] = useState("");
  const [name, setName] = useState("");
  const acct = accountId || list[0]?.id || "";
  const ok = !!acct && looksLikeRegion(region.trim()) && name.trim() !== "";
  return (
    <details className="add-cluster">
      <summary>Add a cluster</summary>
      {available.length > 0 && (
        <div className="form-row">
          <label>
            Found by the scan, not on your list{" "}
            <select
              defaultValue=""
              onChange={(e) => e.target.value && onAdd({ id: e.target.value })}
            >
              <option value="">Pick one…</option>
              {available.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name} · {c.accountName || c.accountId} · {c.region}
                </option>
              ))}
            </select>
          </label>
        </div>
      )}
      <p className="muted small">
        Or add one by name. Kurix reads it from AWS (read-only).
      </p>
      <div className="form-row">
        <select value={acct} onChange={(e) => setAccountId(e.target.value)}>
          {list.map((a) => (
            <option key={a.id} value={a.id}>
              {a.name} ({a.id})
            </option>
          ))}
        </select>
        <input
          placeholder="Region, e.g. eu-central-1"
          value={region}
          onChange={(e) => setRegion(e.target.value)}
        />
        <input
          placeholder="Cluster name"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
        <button
          type="button"
          className="btn btn-primary"
          disabled={!ok || !signedIn || !!busy}
          onClick={() =>
            onAdd({ accountId: acct, region: region.trim(), name: name.trim() })
          }
        >
          {busy === "add" ? "Adding…" : "Add cluster"}
        </button>
      </div>
      {!signedIn && (
        <p className="muted small">Sign in first to add a cluster.</p>
      )}
    </details>
  );
}

const OTHER = "__other__";

/**
 * Edits one cluster's access: direct, or an SSM tunnel through a bastion host
 * picked from the candidates found for the cluster or typed as an instance
 * ID. Nothing is applied until Save.
 */
function ClusterConfig({
  c,
  initialAccess,
  onDone,
}: {
  c: SavedCluster;
  initialAccess: Access;
  onDone: () => void;
}) {
  const candidates = c.bastions ?? [];
  const known = candidates.some((b) => b.id === c.bastion);
  const [access, setAccess] = useState<Access>(initialAccess);
  const [pick, setPick] = useState(
    c.bastion ? (known ? c.bastion : OTHER) : (candidates[0]?.id ?? OTHER),
  );
  const [manual, setManual] = useState(known ? "" : (c.bastion ?? ""));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string>();
  const bastion = (pick === OTHER ? manual : pick).trim();
  const idOk = /^(i|mi)-[0-9a-f]{8,17}$/.test(bastion);
  const changed =
    access !== c.access || (access === "ssm" && bastion !== (c.bastion ?? ""));
  const valid = access === "direct" || idOk;
  const save = async () => {
    setError(undefined);
    setSaving(true);
    try {
      await setup.saveCluster({
        id: c.id,
        access,
        bastion: access === "ssm" ? bastion : undefined,
      });
      onDone();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setSaving(false);
    }
  };
  return (
    <div className="cluster-config">
      <div className="form-row">
        <label>
          Access{" "}
          <select
            value={access}
            onChange={(e) => setAccess(e.target.value as Access)}
          >
            <option value="direct">
              Direct (the API endpoint is reachable)
            </option>
            <option value="ssm">SSM tunnel through a bastion host</option>
          </select>
        </label>
      </div>
      {access === "ssm" && (
        <div className="form-row">
          <label>
            Bastion host{" "}
            <select value={pick} onChange={(e) => setPick(e.target.value)}>
              {candidates.map((b) => (
                <option key={b.id} value={b.id}>
                  {bastionLabel(b)}
                </option>
              ))}
              <option value={OTHER}>Other instance ID (advanced)…</option>
            </select>
          </label>
          {pick === OTHER && (
            <input
              placeholder="i-0123456789abcdef0"
              value={manual}
              onChange={(e) => setManual(e.target.value)}
              spellCheck={false}
            />
          )}
        </div>
      )}
      {access === "ssm" && pick !== OTHER && (
        <p className="muted small">
          {candidates.find((b) => b.id === pick)?.reason}
          {candidates.find((b) => b.id === pick)?.name
            ? ` · Saved by its Name tag "${candidates.find((b) => b.id === pick)?.name}": if the instance is replaced (an Auto Scaling group, a rebuild), Kurix finds the new one with the same name.`
            : " · This instance has no Name tag, so it is saved by instance ID and will not follow a replacement."}
        </p>
      )}
      {access === "ssm" && pick === OTHER && manual && !idOk && (
        <p className="muted small">
          That is not an EC2 or managed instance ID (i-… or mi-…).
        </p>
      )}
      <PrometheusConfig context={c.context} />
      <ErrorLine error={error} />
      <div className="form-row">
        <button
          type="button"
          className="btn btn-primary"
          disabled={saving || !changed || !valid}
          onClick={save}
        >
          {saving ? "Saving…" : "Save"}
        </button>{" "}
        <button
          type="button"
          className="btn"
          disabled={saving}
          onClick={onDone}
        >
          Cancel
        </button>
        <span className="muted small">
          Saving reconnects the cluster with these settings. Nothing changes in
          AWS.
        </span>
      </div>
    </div>
  );
}

/** Which Prometheus service draws this cluster's charts; empty means find it automatically. */
function PrometheusConfig({ context }: { context: string }) {
  const cur = useApi((s) => setup.metricsConfig(context, s), [context], 0);
  const [value, setValue] = useState<string>();
  const [msg, setMsg] = useState<string>();
  const [error, setError] = useState<string>();
  const shown = value ?? cur.data?.target ?? "";
  const save = async (target: string) => {
    setError(undefined);
    try {
      await setup.setMetricsConfig(context, target);
      setValue(undefined);
      cur.reload();
      clearShared();
      window.dispatchEvent(new Event("kurix:refresh"));
      setMsg(
        target ? "Saved. Charts will use it." : "Back to automatic discovery.",
      );
    } catch (e) {
      setMsg(undefined);
      setError(e instanceof Error ? e.message : String(e));
    }
  };
  return (
    <div className="form-row">
      <label>
        Prometheus for charts{" "}
        <input
          style={{ minWidth: 300 }}
          placeholder="Automatic, or namespace/service:port (monitoring/prometheus-server:80)"
          value={shown}
          spellCheck={false}
          onChange={(e) => setValue(e.target.value)}
        />
      </label>
      <button
        type="button"
        className="btn"
        disabled={shown === (cur.data?.target ?? "")}
        onClick={() => void save(shown.trim())}
      >
        Save Prometheus
      </button>
      {cur.data?.target && (
        <button type="button" className="btn" onClick={() => void save("")}>
          Use automatic
        </button>
      )}
      {msg && <span className="muted small">{msg}</span>}
      <ErrorLine error={error} />
    </div>
  );
}
