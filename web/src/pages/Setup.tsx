import { type ReactNode, useEffect, useMemo, useState } from "react";
import { setup } from "../lib/api";
import {
  accessLabel,
  bastionLabel,
  byAccount,
  choiceProblem,
  COMMON_REGIONS,
  endpointLabel,
  initialChoice,
  looksLikeRegion,
  looksLikeStartUrl,
  parseRegions,
} from "../lib/setup";
import type {
  Access,
  Account,
  Cluster,
  Configured,
  Inventory,
  Selection,
  SetupStatus,
} from "../lib/types";
import { useApi } from "../lib/useApi";

/**
 * Connect AWS: sign in with AWS SSO, choose accounts and roles, discover
 * EKS clusters and bastion hosts, then write kubeconfig contexts.
 */
export function Setup() {
  const status = useApi((s) => setup.status({}, s), [], 0);
  const st = status.data;
  // Poll quickly while something runs in the background.
  const busy =
    st?.login.state === "pending" || st?.discovery.state === "running";
  useEffect(() => {
    if (!busy) return;
    const id = window.setInterval(status.reload, 1500);
    return () => window.clearInterval(id);
  }, [busy, status.reload]);

  // Either sign-in unlocks the next steps: SSO, or pasted STS credentials.
  const signedIn = !!st?.signedIn || (st?.sts?.length ?? 0) > 0;
  const [inventoryTick, setInventoryTick] = useState(0);
  const discoveryState = st?.discovery.state;
  useEffect(() => {
    if (discoveryState === "done") setInventoryTick((t) => t + 1);
  }, [discoveryState]);

  return (
    <section className="page setup">
      <header className="page-header">
        <div>
          <h1>Connect AWS</h1>
          <p className="muted">
            Sign in once with AWS SSO (or paste temporary credentials), find the
            accounts and regions that have EKS clusters, discover the clusters
            and their bastion hosts, and let Kurix configure access. Every AWS
            call is read-only, and nothing is changed in any cluster.
          </p>
        </div>
      </header>
      {status.error && (
        <div className="alert" role="alert">
          <strong>Could not load setup.</strong> {status.error}
        </div>
      )}
      {st && (
        <>
          <SignInStep st={st} onChange={status.reload} />
          {signedIn && <AccountsStep st={st} onStarted={status.reload} />}
          {signedIn && (
            <DiscoveryStep
              st={st}
              inventoryTick={inventoryTick}
              onCancel={status.reload}
            />
          )}
          <p className="muted small files">
            Kurix keeps its files in <code>{st.paths.kubeconfig}</code> and{" "}
            <code>{st.paths.awsConfig}</code>. The SSO token is cached by the
            AWS CLI in <code>{st.paths.tokenCache}</code>, and pasted
            credentials are kept in <code>{st.paths.credentials}</code>,
            readable only by you. Your own <code>~/.aws/config</code> and{" "}
            <code>~/.kube/config</code> are not changed.
          </p>
        </>
      )}
    </section>
  );
}

function Step({
  n,
  title,
  done,
  children,
}: {
  n: number;
  title: string;
  done?: boolean;
  children: ReactNode;
}) {
  return (
    <div className="card step">
      <h2>
        <span className={`step-num${done ? " done" : ""}`}>
          {done ? "✓" : n}
        </span>
        {title}
      </h2>
      <div className="step-body">{children}</div>
    </div>
  );
}

function ErrorLine({ error }: { error?: string }) {
  if (!error) return null;
  return (
    <div className="alert" role="alert">
      {error}
    </div>
  );
}

// ---- Step 1 ----------------------------------------------------------------

function SignInStep({
  st,
  onChange,
}: {
  st: SetupStatus;
  onChange: () => void;
}) {
  const sts = st.sts ?? [];
  const [method, setMethod] = useState<"sso" | "sts">(
    !st.sso.startUrl && sts.length > 0 ? "sts" : "sso",
  );
  return (
    <Step n={1} title="Sign in to AWS" done={st.signedIn || sts.length > 0}>
      <Tools st={st} />
      <div className="tabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={method === "sso"}
          className={method === "sso" ? "active" : ""}
          onClick={() => setMethod("sso")}
        >
          AWS SSO{st.signedIn ? " ✓" : ""}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={method === "sts"}
          className={method === "sts" ? "active" : ""}
          onClick={() => setMethod("sts")}
        >
          Paste STS credentials{sts.length > 0 ? ` (${sts.length})` : ""}
        </button>
      </div>
      {method === "sso" ? (
        <SSOSignIn st={st} onChange={onChange} />
      ) : (
        <STSSignIn st={st} onChange={onChange} />
      )}
    </Step>
  );
}

function STSSignIn({
  st,
  onChange,
}: {
  st: SetupStatus;
  onChange: () => void;
}) {
  const [text, setText] = useState("");
  const [name, setName] = useState("");
  const [error, setError] = useState<string>();
  const [added, setAdded] = useState<string>();
  const [working, setWorking] = useState(false);
  const sts = st.sts ?? [];

  const add = async () => {
    setError(undefined);
    setAdded(undefined);
    setWorking(true);
    try {
      const a = await setup.pasteSTS(text, name.trim());
      setText(""); // do not keep secrets on screen
      setName("");
      setAdded(`Added account ${a.name} (${a.id}) as ${a.identity}.`);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setWorking(false);
      onChange();
    }
  };
  const forget = async (id: string) => {
    setError(undefined);
    try {
      await setup.forgetSTS(id);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
    onChange();
  };

  return (
    <>
      {sts.length > 0 && (
        <table className="sts-list">
          <tbody>
            {sts.map((a) => (
              <tr key={a.accountId}>
                <td>
                  <strong>{a.name}</strong>{" "}
                  <span className="mono muted">{a.accountId}</span>
                  <div className="muted small mono">{a.identity}</div>
                </td>
                <td>
                  {a.expired ? (
                    <span className="badge badge-critical">
                      Expired: paste fresh credentials
                    </span>
                  ) : a.expiresAt ? (
                    <span className="muted small">
                      valid until {new Date(a.expiresAt).toLocaleString()}
                    </span>
                  ) : (
                    <span className="muted small">expiry not known</span>
                  )}
                </td>
                <td className="actions">
                  <button
                    type="button"
                    className="btn"
                    onClick={() => void forget(a.accountId)}
                  >
                    Forget
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <form
        className="sts-form"
        onSubmit={(e) => {
          e.preventDefault();
          if (text.trim()) void add();
        }}
      >
        <label className="field">
          <span>Temporary credentials</span>
          <textarea
            rows={5}
            spellCheck={false}
            autoComplete="off"
            value={text}
            placeholder={
              '$Env:AWS_ACCESS_KEY_ID="ASIA…"\n$Env:AWS_SECRET_ACCESS_KEY="…"\n$Env:AWS_SESSION_TOKEN="…"'
            }
            onChange={(e) => setText(e.target.value)}
          />
        </label>
        <div className="form-row">
          <label className="field grow">
            <span>Account name (optional, used in context names)</span>
            <input
              value={name}
              placeholder="sandbox"
              onChange={(e) => setName(e.target.value)}
            />
          </label>
          <button
            type="submit"
            className="btn btn-primary"
            disabled={!text.trim() || working}
          >
            {working ? "Checking…" : "Check and add"}
          </button>
        </div>
      </form>
      <p className="muted small">
        Copy the PowerShell, bash or cmd lines (or the credentials-file block)
        from your AWS access portal's “Access keys” page, or the JSON from{" "}
        <code>aws sts get-session-token</code>. Kurix checks them with{" "}
        <code>sts:GetCallerIdentity</code> and stores them only on this machine.
        Paste fresh ones when they expire.
      </p>
      {added && <p className="ok-line">{added}</p>}
      <ErrorLine error={error} />
    </>
  );
}

function SSOSignIn({
  st,
  onChange,
}: {
  st: SetupStatus;
  onChange: () => void;
}) {
  const [startUrl, setStartUrl] = useState(st.sso.startUrl);
  const [region, setRegion] = useState(st.sso.region);
  const [editing, setEditing] = useState(!st.sso.startUrl);
  const [error, setError] = useState<string>();
  const [working, setWorking] = useState(false);
  const login = st.login;
  const pending = login.state === "pending" && login.device;

  const valid = looksLikeStartUrl(startUrl) && looksLikeRegion(region);

  const signIn = async () => {
    setError(undefined);
    setWorking(true);
    // Open the tab now, while this is still the user's click, so the
    // browser does not block it; point it at AWS once the code is ready.
    const tab = window.open("", "_blank");
    try {
      const j = await setup.login({
        startUrl: startUrl.trim(),
        region: region.trim(),
      });
      if (tab && j.device) {
        tab.opener = null;
        tab.location.href = j.device.verificationUriComplete;
      } else tab?.close();
      setEditing(false);
    } catch (e) {
      tab?.close();
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setWorking(false);
      onChange();
    }
  };

  const act = async (fn: () => Promise<unknown>) => {
    setError(undefined);
    try {
      await fn();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
    onChange();
  };

  return (
    <>
      {st.signedIn && !editing && !pending && (
        <div className="row">
          <p>
            Signed in to <strong>{st.sso.startUrl}</strong> ({st.sso.region})
            {st.expiresAt && (
              <span className="muted">
                {" "}
                · token valid until {new Date(st.expiresAt).toLocaleString()}
              </span>
            )}
          </p>
          <div className="actions">
            <button
              type="button"
              className="btn"
              onClick={() => setEditing(true)}
            >
              Change
            </button>
            <button
              type="button"
              className="btn"
              onClick={() => act(setup.logout)}
            >
              Sign out
            </button>
          </div>
        </div>
      )}
      {(!st.signedIn || editing) && !pending && (
        <form
          className="form-row"
          onSubmit={(e) => {
            e.preventDefault();
            if (valid) void signIn();
          }}
        >
          <label className="field grow">
            <span>SSO start URL</span>
            <input
              value={startUrl}
              placeholder="https://my-org.awsapps.com/start"
              onChange={(e) => setStartUrl(e.target.value)}
            />
          </label>
          <label className="field">
            <span>Identity Center region</span>
            <input
              list="kurix-regions"
              value={region}
              placeholder="eu-west-1"
              onChange={(e) => setRegion(e.target.value)}
            />
            <datalist id="kurix-regions">
              {COMMON_REGIONS.map((r) => (
                <option key={r} value={r} />
              ))}
            </datalist>
          </label>
          <button
            type="submit"
            className="btn btn-primary"
            disabled={!valid || working}
          >
            {working ? "Starting…" : "Sign in"}
          </button>
          {st.signedIn && (
            <button
              type="button"
              className="btn"
              onClick={() => setEditing(false)}
            >
              Cancel
            </button>
          )}
        </form>
      )}
      {!st.signedIn && !pending && (
        <p className="muted small">
          The start URL is your AWS access portal (the page you sign in to AWS
          from). The region is where your organisation runs IAM Identity Center;
          the portal's sign-in page shows it in its address.
        </p>
      )}
      {pending && login.device && (
        <div className="device">
          <p>
            Approve the sign-in in your browser. A tab should have opened; if
            not,{" "}
            <a
              href={login.device.verificationUriComplete}
              target="_blank"
              rel="noreferrer"
            >
              open the AWS sign-in page
            </a>
            .
          </p>
          <p>
            Check that AWS shows this code:{" "}
            <span className="code">{login.device.userCode}</span>
          </p>
          <p className="muted small">
            Waiting for approval… (the code expires at{" "}
            {new Date(login.device.expiresAt).toLocaleTimeString()})
          </p>
          <button
            type="button"
            className="btn"
            onClick={() => act(setup.cancelLogin)}
          >
            Cancel
          </button>
        </div>
      )}
      {login.state === "error" && <ErrorLine error={login.error} />}
      <ErrorLine error={error} />
    </>
  );
}

function Tools({ st }: { st: SetupStatus }) {
  if (!st.tools?.length) return null;
  const missing = st.tools.filter((t) => !t.ok);
  return (
    <ul className="tools">
      {st.tools.map((t) => (
        <li key={t.name} className={t.ok ? "ok" : "missing"}>
          <span className="tool-mark">{t.ok ? "✓" : "!"}</span>
          <strong>{t.name}</strong>
          {t.ok ? (
            <span className="muted"> {t.version}</span>
          ) : (
            <span className="muted"> needed for {t.need}</span>
          )}
          {!t.ok && t.hint && <code className="hint">{t.hint}</code>}
        </li>
      ))}
      {missing.length > 0 && (
        <li className="muted small">
          You can sign in and discover clusters without these; connecting to a
          cluster needs them.
        </li>
      )}
    </ul>
  );
}

// ---- Step 2 ----------------------------------------------------------------

interface Choice {
  role: string;
  skip: boolean;
}

function AccountsStep({
  st,
  onStarted,
}: {
  st: SetupStatus;
  onStarted: () => void;
}) {
  const [refresh, setRefresh] = useState(0);
  const accounts = useApi(
    (s) => setup.accounts(refresh > 0, s),
    [
      refresh,
      st.sso.startUrl,
      (st.sts ?? []).map((a) => a.accountId + a.expiresAt).join(),
    ],
    0,
  );
  const list: Account[] = accounts.data?.accounts ?? [];
  const [choices, setChoices] = useState<Record<string, Choice>>({});
  const [allRegions, setAllRegions] = useState(true);
  const [regionText, setRegionText] = useState("");
  const [q, setQ] = useState("");
  const [error, setError] = useState<string>();
  const running = st.discovery.state === "running";

  useEffect(() => {
    if (!accounts.data) return;
    const next: Record<string, Choice> = {};
    for (const a of accounts.data.accounts ?? [])
      next[a.id] = { role: a.role ?? a.roles[0] ?? "", skip: !!a.skip };
    setChoices(next);
    const regions = accounts.data.regions ?? [];
    setAllRegions(regions.length === 0);
    setRegionText(regions.join(", "));
  }, [accounts.data]);

  const shown = list.filter(
    (a) =>
      !q ||
      `${a.name} ${a.id} ${a.email ?? ""}`
        .toLowerCase()
        .includes(q.toLowerCase()),
  );
  const chosen = list.filter(
    (a) => choices[a.id] && !choices[a.id].skip && choices[a.id].role,
  );
  const regions = parseRegions(regionText);
  const badRegion =
    !allRegions &&
    (regions.length === 0 || regions.some((r) => !looksLikeRegion(r)));

  const setChoice = (id: string, c: Partial<Choice>) =>
    setChoices((prev) => ({ ...prev, [id]: { ...prev[id], ...c } }));
  const setAll = (skip: boolean) =>
    setChoices((prev) =>
      Object.fromEntries(
        Object.entries(prev).map(([id, c]) => [
          id,
          { ...c, skip: shown.some((a) => a.id === id) ? skip : c.skip },
        ]),
      ),
    );

  const discover = async () => {
    setError(undefined);
    try {
      await setup.saveAccounts(
        list.map((a) => ({
          id: a.id,
          role: choices[a.id]?.role ?? "",
          skip: !!choices[a.id]?.skip,
        })),
        allRegions ? [] : regions,
      );
      await setup.discover();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
    onStarted();
  };

  return (
    <Step
      n={2}
      title="Choose accounts and roles"
      done={st.clusters > 0 || !!st.scannedAt}
    >
      {accounts.loading && !accounts.data && (
        <p className="muted">Listing your AWS accounts and roles…</p>
      )}
      <ErrorLine error={accounts.error} />
      {accounts.data && (
        <>
          <div className="form-row">
            <p className="grow">
              You can use <strong>{list.length}</strong> AWS account
              {list.length === 1 ? "" : "s"}. Kurix scans each chosen account
              with the role you pick; a read-only role is enough.
            </p>
            <label className="field">
              <span>Search</span>
              <input
                type="search"
                value={q}
                placeholder="Account name or ID"
                onChange={(e) => setQ(e.target.value)}
              />
            </label>
            <button
              type="button"
              className="btn"
              onClick={() => setRefresh((n) => n + 1)}
              disabled={accounts.loading}
            >
              {accounts.loading ? "Listing…" : "Refresh list"}
            </button>
          </div>
          <div className="scroll">
            <table>
              <thead>
                <tr>
                  <th>
                    <input
                      type="checkbox"
                      aria-label="Scan all shown accounts"
                      checked={
                        shown.length > 0 &&
                        shown.every((a) => !choices[a.id]?.skip)
                      }
                      onChange={(e) => setAll(!e.target.checked)}
                    />
                  </th>
                  <th>Account</th>
                  <th>ID</th>
                  <th>Role used for discovery and access</th>
                </tr>
              </thead>
              <tbody>
                {shown.map((a) => {
                  const c = choices[a.id] ?? { role: "", skip: false };
                  return (
                    <tr key={a.id} className={c.skip ? "dim" : ""}>
                      <td>
                        <input
                          type="checkbox"
                          aria-label={`Scan ${a.name}`}
                          checked={!c.skip}
                          onChange={(e) =>
                            setChoice(a.id, { skip: !e.target.checked })
                          }
                        />
                      </td>
                      <td>
                        {a.name}
                        {a.email && (
                          <div className="muted small">{a.email}</div>
                        )}
                      </td>
                      <td className="mono">{a.id}</td>
                      <td>
                        {a.auth === "sts" ? (
                          <span className="muted" title={a.identity}>
                            Pasted credentials
                          </span>
                        ) : a.roles.length === 0 ? (
                          <span className="muted">No roles</span>
                        ) : (
                          <select
                            value={c.role}
                            onChange={(e) =>
                              setChoice(a.id, { role: e.target.value })
                            }
                          >
                            {a.roles.map((r) => (
                              <option key={r} value={r}>
                                {r}
                              </option>
                            ))}
                          </select>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          <div className="form-row regions">
            <label className="check">
              <input
                type="radio"
                checked={allRegions}
                onChange={() => setAllRegions(true)}
              />{" "}
              Every region enabled in each account
            </label>
            <label className="check">
              <input
                type="radio"
                checked={!allRegions}
                onChange={() => setAllRegions(false)}
              />{" "}
              Only these regions
            </label>
            {!allRegions && (
              <label className="field grow">
                <span>Regions (comma separated)</span>
                <input
                  value={regionText}
                  placeholder="eu-west-1, us-east-1"
                  onChange={(e) => setRegionText(e.target.value)}
                />
              </label>
            )}
          </div>
          <div className="form-row">
            <button
              type="button"
              className="btn btn-primary"
              disabled={running || chosen.length === 0 || badRegion}
              onClick={discover}
            >
              {running
                ? "Discovering…"
                : `Discover EKS clusters in ${chosen.length} account${chosen.length === 1 ? "" : "s"}`}
            </button>
            {badRegion && (
              <span className="muted small">
                Enter regions such as eu-west-1.
              </span>
            )}
          </div>
        </>
      )}
      <ErrorLine error={error} />
    </Step>
  );
}

// ---- Step 3 and 4 ----------------------------------------------------------

type Choices = Record<
  string,
  Selection & { selected: boolean; other?: boolean }
>;

function DiscoveryStep({
  st,
  inventoryTick,
  onCancel,
}: {
  st: SetupStatus;
  inventoryTick: number;
  onCancel: () => void;
}) {
  const inv = useApi((s) => setup.inventory(s), [inventoryTick], 0);
  const d = st.discovery;
  const p = d.progress;
  const running = d.state === "running";

  if (!running && d.state !== "error" && inv.data?.scannedAt)
    return <InventoryView inv={inv.data} />;
  return (
    <>
      <Step n={3} title="Discover EKS clusters and bastion hosts">
        {running && (
          <div className="progress-box">
            <div className="progress">
              <div
                className="progress-bar"
                style={{
                  width: `${p.accountsTotal ? Math.round((100 * p.accountsDone) / p.accountsTotal) : 0}%`,
                }}
              />
            </div>
            <p>
              Scanned {p.accountsDone} of {p.accountsTotal} accounts ·{" "}
              {p.regionsScanned} regions · found {p.clustersFound} clusters in{" "}
              {p.accountsWithEks} accounts
              {p.currentAccount && (
                <span className="muted"> · now {p.currentAccount}</span>
              )}
            </p>
            <button
              type="button"
              className="btn"
              onClick={async () => {
                await setup.cancelDiscover();
                onCancel();
              }}
            >
              Stop
            </button>
          </div>
        )}
        {d.state === "error" && <ErrorLine error={d.error} />}
        {!running && !inv.data?.scannedAt && (
          <p className="muted">Pick accounts above and start discovery.</p>
        )}
        <ErrorLine error={inv.error} />
      </Step>
    </>
  );
}

function InventoryView({ inv }: { inv: Inventory }) {
  const clusters = useMemo(() => inv.clusters ?? [], [inv.clusters]);
  const [choices, setChoices] = useState<Choices>({});
  const [result, setResult] = useState<{
    configured: Configured[];
    kubeconfig: string;
  }>();
  const [error, setError] = useState<string>();
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setChoices(
      Object.fromEntries(clusters.map((c) => [c.id, initialChoice(c)])),
    );
  }, [clusters]);

  const accountsWithEks = new Set(clusters.map((c) => c.accountId)).size;
  const selected = clusters.filter((c) => choices[c.id]?.selected);
  const problems = selected
    .map((c) => [c, choiceProblem(c, choices[c.id])] as const)
    .filter(([, msg]) => msg);

  const set = (id: string, v: Partial<Choices[string]>) =>
    setChoices((prev) => ({ ...prev, [id]: { ...prev[id], ...v } }));

  const configure = async () => {
    setError(undefined);
    setSaving(true);
    try {
      setResult(
        await setup.configure(
          selected.map((c) => ({
            id: c.id,
            access: choices[c.id].access,
            bastion:
              choices[c.id].access === "ssm"
                ? choices[c.id].bastion
                : undefined,
          })),
        ),
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <Step n={3} title="Discover EKS clusters and bastion hosts" done>
        <p>
          Found <strong>{clusters.length}</strong> EKS cluster
          {clusters.length === 1 ? "" : "s"} in{" "}
          <strong>{accountsWithEks}</strong> of {inv.scannedAccounts ?? 0}{" "}
          accounts scanned
          {inv.regions?.length
            ? ` (regions ${inv.regions.join(", ")})`
            : " (every enabled region)"}
          <span className="muted">
            {" "}
            · {new Date(inv.scannedAt!).toLocaleString()}
          </span>
        </p>
        {byAccount(clusters).map(([account, list]) => (
          <div key={account} className="account-group">
            <h3>{account}</h3>
            <table>
              <thead>
                <tr>
                  <th />
                  <th>Cluster</th>
                  <th>Region</th>
                  <th>API endpoint</th>
                  <th>Access for {list[0].role}</th>
                  <th>Connect</th>
                  <th>Bastion host (SSM)</th>
                </tr>
              </thead>
              <tbody>
                {list.map((c) => (
                  <ClusterRow
                    key={c.id}
                    c={c}
                    choice={choices[c.id]}
                    onChange={(v) => set(c.id, v)}
                  />
                ))}
              </tbody>
            </table>
          </div>
        ))}
        {inv.problems && inv.problems.length > 0 && (
          <details className="problems">
            <summary>
              {inv.problems.length} account or region
              {inv.problems.length === 1 ? "" : "s"} could not be read
            </summary>
            <ul>
              {inv.problems.map((p, i) => (
                <li key={i}>
                  <span className="mono">
                    {p.accountId} {p.region}
                  </span>{" "}
                  {p.message}
                </li>
              ))}
            </ul>
          </details>
        )}
      </Step>

      <Step n={4} title="Configure access" done={!!result}>
        <p>
          Kurix writes one kubeconfig context per cluster, signed in with{" "}
          <code>aws eks get-token</code> and your SSO role (no keys are stored).
          Private clusters connect through an SSM port forward on their bastion
          host, which Kurix opens when you connect.
        </p>
        <div className="form-row">
          <button
            type="button"
            className="btn btn-primary"
            disabled={saving || selected.length === 0 || problems.length > 0}
            onClick={configure}
          >
            {saving
              ? "Writing…"
              : `Configure ${selected.length} cluster${selected.length === 1 ? "" : "s"}`}
          </button>
          {problems.length > 0 && (
            <span className="muted small">
              {problems[0][0].name}: {problems[0][1]}
            </span>
          )}
        </div>
        <ErrorLine error={error} />
        {result && <ConfiguredList result={result} />}
      </Step>
    </>
  );
}

function ClusterRow({
  c,
  choice,
  onChange,
}: {
  c: Cluster;
  choice?: Choices[string];
  onChange: (v: Partial<Choices[string]>) => void;
}) {
  if (!choice) return null;
  const ep = endpointLabel(c);
  const bastions = c.bastions ?? [];
  const other =
    choice.other ||
    (choice.bastion !== undefined &&
      choice.bastion !== "" &&
      !bastions.some((b) => b.id === choice.bastion));
  return (
    <>
      <tr className={choice.selected ? "" : "dim"}>
        <td>
          <input
            type="checkbox"
            aria-label={`Configure ${c.name}`}
            checked={choice.selected}
            onChange={(e) => onChange({ selected: e.target.checked })}
          />
        </td>
        <td>
          <strong>{c.name}</strong>
          <div className="muted small">
            {c.version && `Kubernetes ${c.version}`}{" "}
            {c.status && c.status !== "ACTIVE" && `· ${c.status}`}
            {c.configured && (
              <span className="badge badge-healthy">configured</span>
            )}
          </div>
        </td>
        <td className="mono">{c.region}</td>
        <td>
          <span className={`badge badge-${ep.tone}`}>{ep.label}</span>
        </td>
        <td>
          {c.accessEntry === "found" && (
            <span className="badge badge-healthy">Access entry</span>
          )}
          {c.accessEntry === "missing" && (
            <span className="badge badge-warning">No access entry</span>
          )}
          {(!c.accessEntry || c.accessEntry === "unknown") && (
            <span className="muted small">
              Not checked{c.authMode === "CONFIG_MAP" ? " (aws-auth)" : ""}
            </span>
          )}
        </td>
        <td>
          <select
            value={choice.access ?? ""}
            onChange={(e) => {
              const access = (e.target.value || undefined) as
                | Access
                | undefined;
              onChange({
                access,
                bastion:
                  access === "ssm"
                    ? (choice.bastion ?? bastions[0]?.id)
                    : choice.bastion,
                selected: !!access || choice.selected,
              });
            }}
          >
            {!choice.access && (
              <option value="">{accessLabel("unreachable")}</option>
            )}
            {c.publicAccess && <option value="direct">Direct</option>}
            {!c.publicAccess && c.recommended === "direct" && (
              <option value="direct">Direct</option>
            )}
            {c.privateAccess && <option value="ssm">SSM tunnel</option>}
          </select>
        </td>
        <td>
          {choice.access === "ssm" ? (
            <div className="bastion-pick">
              <select
                value={other ? "__other" : (choice.bastion ?? "")}
                onChange={(e) =>
                  e.target.value === "__other"
                    ? onChange({ other: true, bastion: "" })
                    : onChange({ other: false, bastion: e.target.value })
                }
              >
                {bastions.length === 0 && (
                  <option value="">No bastion found</option>
                )}
                {bastions.map((b) => (
                  <option key={b.id} value={b.id}>
                    {bastionLabel(b)}
                  </option>
                ))}
                <option value="__other">Another instance ID…</option>
              </select>
              {other && (
                <input
                  className="mono"
                  value={choice.bastion ?? ""}
                  placeholder="i-0123456789abcdef0"
                  onChange={(e) => onChange({ bastion: e.target.value.trim() })}
                />
              )}
            </div>
          ) : (
            <span className="muted">-</span>
          )}
        </td>
      </tr>
      {c.notes && c.notes.length > 0 && (
        <tr className="notes">
          <td />
          <td colSpan={6} className="muted small">
            {c.notes.map((n, i) => (
              <div key={i}>{n}</div>
            ))}
          </td>
        </tr>
      )}
    </>
  );
}

function ConfiguredList({
  result,
}: {
  result: { configured: Configured[]; kubeconfig: string };
}) {
  const [connecting, setConnecting] = useState<string>();
  const [error, setError] = useState<string>();
  const connect = async (context: string) => {
    setError(undefined);
    setConnecting(context);
    try {
      await setup.connect(context);
      window.location.assign("/");
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setConnecting(undefined);
    }
  };
  const tunnels = result.configured.filter((c) => c.access === "ssm");
  return (
    <div className="configured">
      <table>
        <thead>
          <tr>
            <th>Context</th>
            <th>Access</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {result.configured.map((c) => (
            <tr key={c.context}>
              <td className="mono">{c.context}</td>
              <td>
                {accessLabel(c.access)}
                {c.access === "ssm" && (
                  <span className="muted small">
                    {" "}
                    via {c.bastion} on 127.0.0.1:{c.port}
                  </span>
                )}
              </td>
              <td>
                <button
                  type="button"
                  className="btn btn-primary"
                  disabled={!!connecting}
                  onClick={() => connect(c.context)}
                >
                  {connecting === c.context ? "Connecting…" : "Connect"}
                </button>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      <ErrorLine error={error} />
      <p className="muted small">
        To use these contexts with kubectl too (PowerShell):
      </p>
      <pre>{`$env:KUBECONFIG = "${result.kubeconfig}"
kubectl config get-contexts${tunnels.length ? `\nnode kurix.cjs tunnel "${tunnels[0].context}"   # keeps a private cluster's tunnel open for kubectl` : ""}`}</pre>
    </div>
  );
}
