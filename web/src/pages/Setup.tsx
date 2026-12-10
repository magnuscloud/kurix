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
  SavedCluster,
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
    // Quickly while something runs; otherwise every 30 s, so an expiring
    // or expired sign-in shows without reloading the page.
    const id = window.setInterval(status.reload, busy ? 1500 : 30_000);
    return () => window.clearInterval(id);
  }, [busy, status.reload]);

  // Either sign-in unlocks the next steps: SSO, or pasted STS credentials
  // that have not run out.
  const signedIn = !!st && usableSignIn(st);
  // After a sign-in runs out, the last account list and discovery stay on
  // screen, marked as out of date, until the user signs in again.
  const stale = !!st && !signedIn && (st.accounts > 0 || !!st.scannedAt);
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
          {(signedIn || stale || st.configured > 0) && (
            <MyClusters signedIn={signedIn} inventoryTick={inventoryTick} />
          )}
          {(signedIn || stale) && (
            <AccountsStep st={st} stale={stale} onStarted={status.reload} />
          )}
          {(signedIn || stale) && (
            <DiscoveryStep
              st={st}
              stale={stale}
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

/** How long before a sign-in runs out Kurix starts to warn. */
const WARN_MS = 15 * 60_000;

function usableSignIn(st: SetupStatus): boolean {
  return st.signedIn || (st.sts ?? []).some((a) => !a.expired);
}

function minutesLeft(iso?: string): number | undefined {
  if (!iso) return undefined;
  return Math.max(
    0,
    Math.round((new Date(iso).getTime() - Date.now()) / 60_000),
  );
}

function expiringSoon(iso?: string): boolean {
  if (!iso) return false;
  const left = new Date(iso).getTime() - Date.now();
  return left > 0 && left < WARN_MS;
}

/** The SSO sign-in runs out soon and Kurix cannot renew it by itself. */
function ssoExpiringSoon(st: SetupStatus): boolean {
  return st.ssoState === "valid" && !st.renews && expiringSoon(st.expiresAt);
}

type StepState = "done" | "warn" | "expired" | "stale";

function Step({
  n,
  title,
  done,
  state,
  note,
  children,
}: {
  n: number;
  title: string;
  done?: boolean;
  state?: StepState;
  note?: string;
  children: ReactNode;
}) {
  const s: StepState | undefined = state ?? (done ? "done" : undefined);
  const mark = s === "done" ? "✓" : s === "warn" || s === "expired" ? "!" : n;
  return (
    <div className={`card step${s ? ` step-${s}` : ""}`}>
      <h2>
        <span className={`step-num${s ? ` ${s}` : ""}`}>{mark}</span>
        {title}
        {note && (
          <span
            className={`badge ${s === "expired" ? "badge-critical" : "badge-warning"} step-note`}
          >
            {note}
          </span>
        )}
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
  const ok = usableSignIn(st);
  const ssoExpired = st.ssoState === "expired";
  const stsExpired = sts.length > 0 && sts.every((a) => a.expired);
  const soon =
    ssoExpiringSoon(st) ||
    sts.some((a) => !a.expired && expiringSoon(a.expiresAt));
  const state: StepState | undefined = ok
    ? soon
      ? "warn"
      : "done"
    : ssoExpired || stsExpired
      ? "expired"
      : undefined;
  return (
    <Step
      n={1}
      title="Sign in to AWS"
      state={state}
      note={
        state === "expired"
          ? "Sign-in expired"
          : state === "warn"
            ? "Expires soon"
            : undefined
      }
    >
      <Tools st={st} />
      <div className="tabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={method === "sso"}
          className={method === "sso" ? "active" : ""}
          onClick={() => setMethod("sso")}
        >
          AWS SSO{st.signedIn ? " ✓" : ssoExpired ? " (expired)" : ""}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={method === "sts"}
          className={method === "sts" ? "active" : ""}
          onClick={() => setMethod("sts")}
        >
          Paste STS credentials
          {sts.length > 0
            ? ` (${sts.length}${stsExpired ? ", expired" : ""})`
            : ""}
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
                  ) : expiringSoon(a.expiresAt) ? (
                    <span className="badge badge-warning">
                      Expires in {minutesLeft(a.expiresAt)} min: paste fresh
                      credentials soon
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
  const [startUrl, setStartUrl] = useState(
    st.sso.startUrl || st.suggestedSso?.startUrl || "",
  );
  const [region, setRegion] = useState(
    st.sso.region || st.suggestedSso?.region || "",
  );
  const [editing, setEditing] = useState(!st.sso.startUrl);
  const [error, setError] = useState<string>();
  const [working, setWorking] = useState(false);
  const login = st.login;
  const pending = login.state === "pending" && login.device;

  const valid = looksLikeStartUrl(startUrl) && looksLikeRegion(region);

  const signIn = async (
    c = { startUrl: startUrl.trim(), region: region.trim() },
  ) => {
    setError(undefined);
    setWorking(true);
    // Open the tab now, while this is still the user's click, so the
    // browser does not block it; point it at AWS once the code is ready.
    const tab = window.open("", "_blank");
    try {
      const j = await setup.login(c);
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

  const expired = st.ssoState === "expired";
  const soon = ssoExpiringSoon(st);
  const again = () => void signIn({ ...st.sso });

  return (
    <>
      {expired && !editing && !pending && (
        <div className="expired-box" role="alert">
          <div className="row">
            <p>
              <strong>Your AWS sign-in has expired.</strong> Kurix was signed in
              to <strong>{st.sso.startUrl}</strong> ({st.sso.region})
              {st.expiresAt && (
                <> until {new Date(st.expiresAt).toLocaleString()}</>
              )}
              . The accounts and clusters below are from your last sign-in; sign
              in again to list accounts, scan, or connect.
            </p>
            <div className="actions">
              <button
                type="button"
                className="btn btn-primary"
                onClick={again}
                disabled={working}
              >
                {working ? "Starting…" : "Sign in again"}
              </button>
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
        </div>
      )}
      {st.signedIn && !editing && !pending && (
        <div className="row">
          <p>
            Signed in to <strong>{st.sso.startUrl}</strong> ({st.sso.region})
            {st.ssoState === "renewable" ? (
              <span className="muted"> · renewing the token…</span>
            ) : (
              st.expiresAt && (
                <span className="muted">
                  {" "}
                  · token valid until {new Date(st.expiresAt).toLocaleString()}
                  {st.renews &&
                    ", renewed automatically until your AWS SSO session ends"}
                </span>
              )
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
      {soon && !editing && !pending && (
        <div className="warn-box" role="status">
          <span>
            Your AWS sign-in expires in {minutesLeft(st.expiresAt)} min, and
            Kurix cannot renew it. Sign in again now to keep working without
            interruption.
          </span>
          <button
            type="button"
            className="btn btn-primary"
            onClick={again}
            disabled={working}
          >
            {working ? "Starting…" : "Sign in again"}
          </button>
        </div>
      )}
      {st.renewError && !pending && (
        <p className="muted small">
          Could not renew the sign-in just now: {st.renewError}
        </p>
      )}
      {((!st.signedIn && !expired) || editing) && !pending && (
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
          {(st.signedIn || expired) && (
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
      {!st.signedIn && !expired && !pending && (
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
  stale,
  onStarted,
}: {
  st: SetupStatus;
  stale: boolean;
  onStarted: () => void;
}) {
  const [refresh, setRefresh] = useState(0);
  const accounts = useApi(
    (s) => setup.accounts(refresh > 0, s),
    [
      refresh,
      st.sso.startUrl,
      // Signing in again loads the list again, so step 2 picks up again.
      st.ssoState === "expired" || st.ssoState === "none" ? "out" : "in",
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
      done={!stale && (st.clusters > 0 || !!st.scannedAt)}
      state={stale ? "stale" : undefined}
      note={stale ? "From your last sign-in" : undefined}
    >
      {accounts.loading && !accounts.data && (
        <p className="muted">Listing your AWS accounts and roles…</p>
      )}
      {stale ? (
        <p className="muted">
          Sign in again (step 1) to list your accounts again or start a new
          scan. The list below is what Kurix saw last time.
        </p>
      ) : (
        <ErrorLine error={accounts.error} />
      )}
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
              disabled={accounts.loading || stale}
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
              disabled={running || stale || chosen.length === 0 || badRegion}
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
  stale,
  inventoryTick,
  onCancel,
}: {
  st: SetupStatus;
  stale: boolean;
  inventoryTick: number;
  onCancel: () => void;
}) {
  const inv = useApi((s) => setup.inventory(s), [inventoryTick], 0);
  const d = st.discovery;
  const p = d.progress;
  const running = d.state === "running";

  // Keep the last inventory on screen when a new scan fails (for example
  // because the sign-in ran out part way): it is still the best we know.
  if (!running && inv.data?.scannedAt)
    return (
      <InventoryView
        inv={inv.data}
        stale={stale}
        error={d.state === "error" ? d.error : undefined}
      />
    );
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

function InventoryView({
  inv,
  stale,
  error: scanError,
}: {
  inv: Inventory;
  stale: boolean;
  error?: string;
}) {
  const clusters = useMemo(() => inv.clusters ?? [], [inv.clusters]);
  const [choices, setChoices] = useState<Choices>({});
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
      await setup.configure(
        selected.map((c) => ({
          id: c.id,
          access: choices[c.id].access,
          bastion:
            choices[c.id].access === "ssm" ? choices[c.id].bastion : undefined,
        })),
      );
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <Step
        n={3}
        title="Discover EKS clusters and bastion hosts"
        done={!stale}
        state={stale ? "stale" : undefined}
        note={stale ? "Out of date" : undefined}
      >
        {stale && (
          <p className="stale-line">
            These results are from {new Date(inv.scannedAt!).toLocaleString()},
            before your AWS sign-in expired. They are shown for reference; sign
            in again to scan again or configure access.
          </p>
        )}
        {scanError && (
          <div className="alert" role="alert">
            The last scan did not finish: {scanError}. The results below are
            from the scan before it.
          </div>
        )}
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

      <details className="problems">
        <summary>Change access for a cluster</summary>
        <p className="muted small">
          Choose direct access or a bastion host in the table above, then apply.
          Clusters on your list above are already set up.
        </p>
        <div className="form-row">
          <button
            type="button"
            className="btn"
            disabled={
              saving || stale || selected.length === 0 || problems.length > 0
            }
            onClick={configure}
          >
            {saving
              ? "Writing…"
              : `Apply the choices above to ${selected.length} cluster${selected.length === 1 ? "" : "s"}`}
          </button>
          {problems.length > 0 && (
            <span className="muted small">
              {problems[0][0].name}: {problems[0][1]}
            </span>
          )}
        </div>
        <ErrorLine error={error} />
      </details>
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

// ---- My clusters -----------------------------------------------------------

/**
 * The person's saved list of EKS clusters, kept across sign-ins. Each row
 * shows whether Kurix can connect (checked after every sign-in), and clusters
 * can be added by name or removed. Nothing changes in AWS or the clusters.
 */
function MyClusters({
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
