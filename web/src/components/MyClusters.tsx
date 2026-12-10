import { useEffect, useState } from "react";
import { setup } from "../lib/api";
import { accessLabel, bastionLabel, looksLikeRegion } from "../lib/setup";
import type { Access, Account, SavedCluster } from "../lib/types";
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
}: {
  signedIn: boolean;
  inventoryTick: number;
}) {
  const list = useApi((s) => setup.clusters(s), [inventoryTick], 0);
  const saved = list.data?.saved ?? [];
  const available = list.data?.available ?? [];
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
      {saved.length === 0 ? (
        <p className="muted">
          No clusters yet. They appear here after a scan, or add one below.
        </p>
      ) : (
        <table>
          <thead>
            <tr>
              <th>Cluster</th>
              <th>Account</th>
              <th>Region</th>
              <th>Access</th>
              <th>Connection</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {saved.map((c) => (
              <SavedRow
                key={c.id}
                c={c}
                signedIn={signedIn}
                busy={busy}
                onConnect={() => connect(c.context)}
                onCheck={() =>
                  run("check:" + c.id, () => setup.checkClusters([c.id]))
                }
                onRemove={() =>
                  run("remove:" + c.id, () => setup.removeCluster(c.id))
                }
                onChanged={list.reload}
              />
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

function SavedRow({
  c,
  signedIn,
  busy,
  onConnect,
  onCheck,
  onRemove,
  onChanged,
}: {
  c: SavedCluster;
  signedIn: boolean;
  busy?: string;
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
          <strong>{c.name}</strong>
          {c.version && (
            <div className="muted small">Kubernetes {c.version}</div>
          )}
        </td>
        <td>{c.accountName || c.accountId}</td>
        <td>{c.region}</td>
        <td>
          {accessLabel(c.access)}
          {c.access === "ssm" && c.bastion && (
            <div className="muted small">via {c.bastion}</div>
          )}
        </td>
        <td>
          <span className={`badge ${st.cls}`}>{st.label}</span>
          {st.detail && <div className="muted small">{st.detail}</div>}
        </td>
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
          <td colSpan={6}>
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
              <option value={OTHER}>Other instance ID…</option>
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
        </p>
      )}
      {access === "ssm" && pick === OTHER && manual && !idOk && (
        <p className="muted small">
          That is not an EC2 or managed instance ID (i-… or mi-…).
        </p>
      )}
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
