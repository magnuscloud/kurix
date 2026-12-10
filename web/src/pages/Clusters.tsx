import { Fragment, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { MyClusters } from "../components/MyClusters";
import { Empty, Page } from "../components/Page";
import { StatusBadge } from "../components/StatusBadge";
import { api, prefetchViews, setup } from "../lib/api";
import { clusterSwitched } from "../lib/cluster";
import { age } from "../lib/format";
import type { FleetCluster } from "../lib/types";
import { useApi } from "../lib/useApi";

/** Health and assessment side by side for every cluster Kurix can reach. */
export function Clusters() {
  const [scanning, setScanning] = useState(false);
  const [open, setOpen] = useState<string>();
  const [switching, setSwitching] = useState<string>();
  const [switchError, setSwitchError] = useState<string>();
  const nav = useNavigate();
  const info = useApi((s) => api.info(s), [], 60_000);
  // Poll quickly while a scan runs in the background.
  const { data, error, loading, refreshedAt, reload } = useApi(
    (s) => api.clusters(false, s),
    [],
    scanning ? 2_000 : 60_000,
  );
  const busy = scanning || !!data?.scanning;
  const done =
    scanning &&
    !!data &&
    !data.scanning &&
    data.clusters.every((c) => c.scanned);
  useEffect(() => {
    if (done) setScanning(false); // the scan we started has finished
  }, [done]);

  const scan = async () => {
    setScanning(true);
    try {
      await api.clusters(true);
    } finally {
      reload();
    }
  };

  const openCluster = async (c: FleetCluster) => {
    setSwitchError(undefined);
    setSwitching(c.context);
    try {
      await setup.connect(c.context);
      clusterSwitched();
      prefetchViews();
      nav("/");
    } catch (e) {
      setSwitchError(e instanceof Error ? e.message : String(e));
    } finally {
      setSwitching(undefined);
    }
  };
  const canSwitch = !!info.data?.setup;
  const signIn = useApi(
    (s) =>
      canSwitch
        ? setup.status({ tools: false }, s)
        : Promise.resolve(undefined),
    [canSwitch],
    60_000,
  );
  const signedIn =
    !!signIn.data &&
    (signIn.data.signedIn || (signIn.data.sts ?? []).some((a) => !a.expired));
  const t = data?.totals;

  return (
    <Page
      title="Clusters"
      subtitle="Your saved clusters, their connection and access, and health and findings across every cluster Kurix can reach"
      loading={loading}
      error={error}
      refreshedAt={refreshedAt}
      onRefresh={reload}
      actions={
        <button
          type="button"
          className="btn btn-primary"
          onClick={() => void scan()}
          disabled={busy}
        >
          {busy ? "Scanning…" : "Scan all clusters"}
        </button>
      }
    >
      {canSwitch ? (
        <MyClusters
          signedIn={signedIn}
          inventoryTick={0}
          fleet={data?.clusters ?? []}
          renderDetail={(f) => <ClusterDetail c={f} />}
        />
      ) : null}
      {busy && (
        <div className="card connecting" role="status">
          <span className="spinner" aria-hidden /> Reading every cluster
          (read-only). Private clusters open an SSM tunnel through their bastion
          first and close it after the scan.
        </div>
      )}
      {switchError && (
        <div className="alert" role="alert">
          <strong>Could not switch.</strong> {switchError}
        </div>
      )}
      {t && (
        <div className="stats">
          <Stat
            label="Clusters"
            value={t.clusters}
            detail={`${t.scanned} scanned${t.unreachable ? `, ${t.unreachable} unreachable` : ""}`}
            tone={t.unreachable ? "tone-warning" : ""}
          />
          <Stat
            label="Health"
            value={t.critical}
            detail={`critical findings · ${t.warning} warnings`}
            tone={
              t.critical
                ? "tone-critical"
                : t.warning
                  ? "tone-warning"
                  : "tone-healthy"
            }
          />
          <Stat
            label="Assessment"
            value={t.assessment.high}
            detail={`high · ${t.assessment.medium} medium · ${t.assessment.low} low`}
            tone={
              t.assessment.high
                ? "tone-critical"
                : t.assessment.medium
                  ? "tone-warning"
                  : "tone-healthy"
            }
          />
          <Stat
            label="Nodes / pods"
            value={`${t.nodes} / ${t.pods}`}
            detail="in scanned clusters"
          />
        </div>
      )}
      {data && !canSwitch && (
        <div className="card">
          {data.clusters.length === 0 ? (
            <Empty>
              No kubeconfig contexts found. Connect AWS or add a context to your
              kubeconfig.
            </Empty>
          ) : (
            <table>
              <thead>
                <tr>
                  <th>Cluster</th>
                  <th>Status</th>
                  <th>Nodes</th>
                  <th>Pods</th>
                  <th>Health findings</th>
                  <th>Assessment (H / M / L)</th>
                  <th>Scanned</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {data.clusters.map((c) => {
                  const isOpen = open === c.context;
                  const reachable = c.scanned && !!c.status;
                  return (
                    <Fragment key={c.context}>
                      <tr
                        className="clickable"
                        onClick={() => setOpen(isOpen ? undefined : c.context)}
                        aria-expanded={isOpen}
                      >
                        <td>
                          <strong>{c.context}</strong>
                          <div className="muted small">
                            {[
                              c.account,
                              c.region,
                              c.access === "ssm" ? "SSM tunnel" : undefined,
                              c.version,
                            ]
                              .filter(Boolean)
                              .join(" · ")}
                          </div>
                        </td>
                        <td>
                          {!c.scanned ? (
                            <span className="muted">Not scanned</span>
                          ) : reachable ? (
                            <StatusBadge status={c.status!} />
                          ) : (
                            <StatusBadge
                              status="critical"
                              label="Unreachable"
                            />
                          )}
                        </td>
                        <td>
                          {reachable
                            ? `${c.nodes.ready}/${c.nodes.total} ready`
                            : "-"}
                        </td>
                        <td>
                          {reachable
                            ? `${c.pods.total}${c.pods.unhealthy ? ` (${c.pods.unhealthy} unhealthy)` : ""}`
                            : "-"}
                        </td>
                        <td>
                          {reachable ? (
                            <>
                              {c.critical > 0 && (
                                <StatusBadge
                                  status="critical"
                                  label={`${c.critical} critical`}
                                />
                              )}
                              {c.warning > 0 && (
                                <StatusBadge
                                  status="warning"
                                  label={`${c.warning} warning`}
                                />
                              )}
                              {c.critical + c.warning === 0 && (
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
                              <span
                                className={
                                  c.assessment.high ? "sev-high" : "muted"
                                }
                              >
                                {c.assessment.high}
                              </span>{" "}
                              /{" "}
                              <span
                                className={
                                  c.assessment.medium ? "sev-medium" : "muted"
                                }
                              >
                                {c.assessment.medium}
                              </span>{" "}
                              /{" "}
                              <span className="muted">{c.assessment.low}</span>
                            </span>
                          ) : (
                            "-"
                          )}
                        </td>
                        <td className="muted small">
                          {c.scannedAt ? `${age(c.scannedAt)} ago` : "-"}
                        </td>
                        <td onClick={(e) => e.stopPropagation()}>
                          {c.active ? (
                            <span className="badge badge-healthy">In use</span>
                          ) : canSwitch && c.switchable ? (
                            <button
                              type="button"
                              className="btn btn-small"
                              disabled={!!switching}
                              onClick={() => void openCluster(c)}
                            >
                              {switching === c.context ? "Connecting…" : "Open"}
                            </button>
                          ) : null}
                        </td>
                      </tr>
                      {isOpen && (
                        <tr className="detail">
                          <td colSpan={8}>
                            <ClusterDetail c={c} />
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
      )}
      <p className="muted small">
        A scan reads each cluster with GET and LIST only, the same checks as the
        Overview, Networking and Security pages. Clusters you have open are read
        through their existing connection; others get a short-lived connection
        that is closed afterwards.
        {!info.data?.setup && " In demo mode the other clusters are synthetic."}
      </p>
    </Page>
  );
}

function ClusterDetail({ c }: { c: FleetCluster }) {
  if (!c.scanned)
    return <p className="muted">Not scanned yet. Use "Scan all clusters".</p>;
  return (
    <div className="finding-detail">
      {c.error && (
        <p className="ctx-error">
          <strong>
            {c.status ? "Partly read: " : "Could not read the cluster: "}
          </strong>
          {c.error}
        </p>
      )}
      {c.top && c.top.length > 0 ? (
        <>
          <h4>Most severe problems</h4>
          <ul className="evidence">
            {c.top.map((p, i) => (
              <li key={i}>
                <StatusBadge
                  status={
                    p.severity === "High"
                      ? "critical"
                      : p.severity.toLowerCase()
                  }
                  label={p.severity}
                />{" "}
                <span className="muted">
                  {p.kind === "health" ? "health" : p.kind}
                </span>{" "}
                {p.text}
              </li>
            ))}
          </ul>
        </>
      ) : (
        c.status && (
          <p className="muted">
            No critical health findings and no high-severity assessment
            findings.
          </p>
        )
      )}
      {c.areas && (
        <p className="muted small">
          {(["network", "security", "config"] as const)
            .filter((a) => c.areas?.[a])
            .map(
              (a) =>
                `${a}: ${c.areas![a]!.high} high, ${c.areas![a]!.medium} medium, ${c.areas![a]!.low} low`,
            )
            .join(" · ")}
          {c.durationMs
            ? ` · scanned in ${(c.durationMs / 1000).toFixed(1)}s`
            : ""}
        </p>
      )}
    </div>
  );
}

function Stat({
  label,
  value,
  detail,
  tone,
}: {
  label: string;
  value: number | string;
  detail?: string;
  tone?: string;
}) {
  return (
    <div className={`stat ${tone ?? ""}`}>
      <span className="stat-label">{label}</span>
      <span className="stat-value">{value}</span>
      {detail && <span className="stat-detail">{detail}</span>}
    </div>
  );
}
