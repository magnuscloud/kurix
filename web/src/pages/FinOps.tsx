import { Fragment, useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { SearchBox } from "../components/Filters";
import {
  FinOpsPage,
  OppDetail,
  oppResource,
  PriorityBadge,
  providerLabel,
  RiskBadge,
  SplitBar,
  Stat,
  useFinOps,
} from "../components/FinOpsBits";
import { MetricCharts } from "../components/MetricCharts";
import { Empty } from "../components/Page";
import { ResourceLink } from "../components/ResourceLink";
import { StatusBadge } from "../components/StatusBadge";
import { saveFinopsSettings } from "../lib/api";
import { cores, efficiencyTone, gib, karpenterLine, overridesText, parseOverrides, pct, PROVISIONER_LABEL, TYPE_LABEL, usd } from "../lib/finops";
import { matches } from "../lib/format";
import type { FinOpsOpportunity, FinOpsReport } from "../lib/types";

const EffBadge = ({ e }: { e: number }) => (e < 0 ? <span className="muted">-</span> : <StatusBadge status={efficiencyTone(e)} label={pct(e)} />);

function Notes({ d }: { d: FinOpsReport }) {
  return (
    <div className="muted small notes">
      {!d.usage.available && (
        <p>
          <strong>Usage is unknown.</strong> {d.usage.reason} Costs are shown by what pods request; the used/idle split, right-sizing and idle detection need Prometheus or
          metrics-server.
        </p>
      )}
      {d.notes.map((n) => (
        <p key={n}>{n}</p>
      ))}
    </div>
  );
}

// ---- Cost overview -----------------------------------------------------------

export function FinOpsOverview() {
  const state = useFinOps();
  const d = state.data;
  const navigate = useNavigate();
  const s = d?.summary;
  const top = (d?.namespaces ?? []).slice(0, 6);
  const topMax = Math.max(1, ...top.map((n) => n.total));
  const eff = s && s.usageKnown && s.compute > 0 ? (100 * s.used) / s.compute : -1;
  return (
    <FinOpsPage title="Cost overview" subtitle="What this cluster costs per month, where it goes, and what could be saved." state={state}>
      {d && s && (
        <>
          <div className="stats">
            <Stat label="Estimated per month" value={usd(s.total)} detail={`${providerLabel(d)} · ${s.nodes} nodes${s.spotNodes ? ` (${s.spotNodes} Spot)` : ""}`} />
            <Stat
              label="Potential savings"
              value={usd(s.savingsConservative)}
              tone={s.savingsConservative > 0 ? "tone-warning" : "tone-healthy"}
              detail={`up to ${usd(s.savingsTotal)} if every opportunity applies · ${s.opportunities} found`}
            />
            <Stat
              label="Compute used"
              value={eff < 0 ? "-" : pct(eff)}
              tone={eff < 0 ? "" : `tone-${efficiencyTone(eff)}`}
              detail={eff < 0 ? "usage unknown" : "of node cost is used by workloads"}
            />
            <Stat
              label="Idle capacity"
              value={usd(s.requestedIdle + s.unallocated)}
              detail={`${usd(s.requestedIdle)} requested but idle · ${usd(s.unallocated)} unallocated`}
            />
          </div>

          <div className="grid-2">
            <div className="card">
              <h2>Where the compute money goes</h2>
              <div className="card-pad">
                <SplitBar used={s.used} idle={s.requestedIdle} unallocated={s.unallocated} known={s.usageKnown} />
              </div>
            </div>
            <div className="card">
              <h2>Cost breakdown</h2>
              <table>
                <tbody>
                  <tr>
                    <td>Compute (nodes)</td>
                    <td className="num">{usd(s.compute)}</td>
                  </tr>
                  <tr>
                    <td>Storage (volume claims)</td>
                    <td className="num">{usd(s.storage)}</td>
                  </tr>
                  <tr>
                    <td>Load balancers</td>
                    <td className="num">{usd(s.loadBalancer)}</td>
                  </tr>
                  {s.controlPlane > 0 && (
                    <tr>
                      <td>Control plane</td>
                      <td className="num">{usd(s.controlPlane)}</td>
                    </tr>
                  )}
                  <tr className="total-row">
                    <td>
                      <strong>Total per month</strong>
                    </td>
                    <td className="num">
                      <strong>{usd(s.total)}</strong>
                    </td>
                  </tr>
                </tbody>
              </table>
              <p className="muted small card-pad">
                CPU: {cores(s.cpuRequested)} of {cores(s.cpuAllocatable)} cores requested{s.usageKnown ? `, ${cores(s.cpuUsed)} used` : ""}. Memory: {gib(s.memRequestedGiB)} of{" "}
                {gib(s.memAllocatableGiB)} requested{s.usageKnown ? `, ${gib(s.memUsedGiB)} used` : ""}.
              </p>
            </div>
          </div>

          <div className="grid-2">
            <div className="card">
              <div className="row card-head">
                <h2>Top namespaces</h2>
                <Link to="/finops/namespaces" className="btn btn-small">
                  All namespaces
                </Link>
              </div>
              <table>
                <tbody>
                  {top.map((n) => (
                    <tr key={n.name} className="clickable" onClick={() => navigate(`/finops/namespaces/${encodeURIComponent(n.name)}`)}>
                      <td className="mono">{n.name}</td>
                      <td className="bar-cell">
                        <div className="hbar">
                          <div style={{ width: `${(100 * n.total) / topMax}%` }} />
                        </div>
                      </td>
                      <td className="num">{usd(n.total)}</td>
                      <td className="num muted">{Math.round(n.sharePct)}%</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <div className="card">
              <div className="row card-head">
                <h2>Biggest opportunities</h2>
                <Link to="/finops/opportunities" className="btn btn-small">
                  All {s.opportunities}
                </Link>
              </div>
              {d.opportunities.length === 0 ? (
                <Empty>No savings opportunities found.</Empty>
              ) : (
                <table>
                  <tbody>
                    {d.opportunities.slice(0, 5).map((o) => (
                      <tr key={o.id} className="clickable" onClick={() => navigate(`/finops/opportunities?open=${encodeURIComponent(o.id)}`)}>
                        <td>
                          <PriorityBadge p={o.priority} />
                        </td>
                        <td>
                          <strong>{o.title}</strong>
                          <div className="muted small">
                            {o.resource.kind} {o.resource.namespace ? `${o.resource.namespace}/` : ""}
                            {o.resource.name}
                          </div>
                        </td>
                        <td className="num">{usd(o.monthlySavings)}</td>
                        <td>
                          <RiskBadge risk={o.risk} />
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            </div>
          </div>
          <p className="muted small">
            Usage: {d.usage.available ? `${d.usage.source}, ${d.usage.window} (confidence ${d.usage.confidence.toLowerCase()})` : "not available"}. Prices: {d.pricing.sources.join("; ") || "-"}.
          </p>
          <Notes d={d} />
        </>
      )}
    </FinOpsPage>
  );
}

// ---- By namespace ----------------------------------------------------------------

export function FinOpsNamespaces() {
  const { name } = useParams();
  return name ? <NamespaceDrill name={name} /> : <NamespaceList />;
}

function NamespaceList() {
  const state = useFinOps();
  const navigate = useNavigate();
  const [q, setQ] = useState("");
  const [system, setSystem] = useState(true);
  const rows = (state.data?.namespaces ?? []).filter((n) => matches(q, n.name) && (system || !/^kube-|-system$/.test(n.name)));
  const max = Math.max(1, ...rows.map((n) => n.total));
  return (
    <FinOpsPage
      title="Cost by namespace"
      subtitle="Each namespace's share of node cost (by what its pods request), plus its volumes and load balancers. Select one to see its workloads."
      state={state}
      actions={
        <>
          <SearchBox value={q} onChange={setQ} />
          <label className="check">
            <input type="checkbox" checked={system} onChange={(e) => setSystem(e.target.checked)} /> System namespaces
          </label>
        </>
      }
    >
      <div className="card">
        {state.data && rows.length === 0 ? (
          <Empty>No namespaces match.</Empty>
        ) : (
          <table>
            <thead>
              <tr>
                <th>Namespace</th>
                <th className="num">Per month</th>
                <th />
                <th className="num">Compute</th>
                <th className="num">Storage</th>
                <th className="num">LB</th>
                <th className="num">CPU used / requested</th>
                <th className="num">Memory used / requested</th>
                <th>Efficiency</th>
                <th className="num">Could save</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((n) => (
                <tr key={n.name} className="clickable" tabIndex={0} onClick={() => navigate(`/finops/namespaces/${encodeURIComponent(n.name)}`)} onKeyDown={(e) => e.key === "Enter" && navigate(`/finops/namespaces/${encodeURIComponent(n.name)}`)}>
                  <td className="mono">{n.name}</td>
                  <td className="num">
                    <strong>{usd(n.total)}</strong>
                  </td>
                  <td className="bar-cell">
                    <div className="hbar">
                      <div style={{ width: `${(100 * n.total) / max}%` }} />
                    </div>
                  </td>
                  <td className="num">{usd(n.compute)}</td>
                  <td className="num">{n.storage ? usd(n.storage) : <span className="muted">-</span>}</td>
                  <td className="num">{n.loadBalancer ? usd(n.loadBalancer) : <span className="muted">-</span>}</td>
                  <td className="num">
                    {state.data?.summary.usageKnown ? cores(n.cpuUsed) : "?"} / {cores(n.cpuRequested)}
                  </td>
                  <td className="num">
                    {state.data?.summary.usageKnown ? gib(n.memUsedGiB) : "?"} / {gib(n.memRequestedGiB)}
                  </td>
                  <td>
                    <EffBadge e={n.efficiency} />
                  </td>
                  <td className="num">{n.savings > 0 ? usd(n.savings) : <span className="muted">-</span>}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
      {state.data && (
        <>
          <p className="muted small">
            Unallocated node capacity ({usd(state.data.summary.unallocated)} a month) is not charged to any namespace: it is shown on the Cost overview. Efficiency is the share of a
            namespace's request cost that its pods actually use.
          </p>
          <Notes d={state.data} />
        </>
      )}
    </FinOpsPage>
  );
}

function NamespaceDrill({ name }: { name: string }) {
  const state = useFinOps();
  const d = state.data;
  const ns = d?.namespaces.find((n) => n.name === name);
  const wls = (d?.workloads ?? []).filter((w) => w.namespace === name);
  const ops = (d?.opportunities ?? []).filter((o) => o.namespace === name);
  const vols = (d?.volumes ?? []).filter((v) => v.namespace === name);
  const lbs = (d?.loadBalancers ?? []).filter((l) => l.namespace === name);
  const [open, setOpen] = useState<string>();
  const [openOp, setOpenOp] = useState<string>();
  return (
    <FinOpsPage
      title={`Cost of ${name}`}
      subtitle="Workloads, volumes and load balancers in this namespace, with what they request, what they use and what could be saved."
      state={state}
      actions={
        <>
          <Link to="/finops/namespaces" className="btn">
            All namespaces
          </Link>
          <Link to={`/namespaces/${encodeURIComponent(name)}`} className="btn">
            Namespace page
          </Link>
        </>
      }
    >
      {d && !ns && <Empty>No cost data for namespace {name}.</Empty>}
      {d && ns && (
        <>
          <div className="stats">
            <Stat label="Per month" value={usd(ns.total)} detail={`${Math.round(ns.sharePct)}% of the cluster`} />
            <Stat label="Compute" value={usd(ns.compute)} detail={`${usd(ns.used)} used · ${usd(ns.requestedIdle)} requested but idle`} />
            <Stat label="Storage + load balancers" value={usd(ns.storage + ns.loadBalancer)} detail={`${vols.length} volumes · ${lbs.length} load balancers`} />
            <Stat label="Could save" value={usd(ns.savings)} tone={ns.savings > 0 ? "tone-warning" : "tone-healthy"} detail={`${ops.length} opportunities`} />
          </div>

          <div className="card">
            <h2>Workloads</h2>
            {wls.length === 0 ? (
              <Empty>No running workloads.</Empty>
            ) : (
              <table>
                <thead>
                  <tr>
                    <th>Workload</th>
                    <th className="num">Pods</th>
                    <th className="num">Per month</th>
                    <th className="num">CPU used (p95) / requested</th>
                    <th className="num">Memory used (p95) / requested</th>
                    <th>Efficiency</th>
                    <th className="num">Could save</th>
                  </tr>
                </thead>
                <tbody>
                  {wls.map((w) => {
                    const k = `${w.kind}/${w.name}`;
                    const known = d.summary.usageKnown;
                    return (
                      <Fragment key={k}>
                        <tr className="clickable" onClick={() => setOpen(open === k ? undefined : k)} aria-expanded={open === k}>
                          <td>
                            <span className="muted">{w.kind}</span>{" "}
                            <ResourceLink kind={w.kind} namespace={w.namespace} name={w.name}>
                              {w.name}
                            </ResourceLink>
                            {w.noRequests && <span className="muted small"> (no requests set)</span>}
                          </td>
                          <td className="num">{w.replicas}</td>
                          <td className="num">
                            <strong>{usd(w.total)}</strong>
                            {w.storage > 0 && <div className="muted small">incl. {usd(w.storage)} storage</div>}
                          </td>
                          <td className="num">
                            {known ? `${cores(w.cpuUsed)} (${cores(w.cpuP95)})` : "?"} / {cores(w.cpuRequested)}
                          </td>
                          <td className="num">
                            {known ? `${gib(w.memUsedGiB)} (${gib(w.memP95GiB)})` : "?"} / {gib(w.memRequestedGiB)}
                          </td>
                          <td>
                            <EffBadge e={w.efficiency} />
                          </td>
                          <td className="num">{w.savings > 0 ? usd(w.savings) : <span className="muted">-</span>}</td>
                        </tr>
                        {open === k && (
                          <tr className="detail">
                            <td colSpan={7}>
                              <MetricCharts target={{ scope: "workload", kind: w.kind, namespace: w.namespace, name: w.name }} fallbackNamespace={w.namespace} />
                            </td>
                          </tr>
                        )}
                      </Fragment>
                    );
                  })}
                </tbody>
              </table>
            )}
            <p className="muted small card-pad">Select a workload to see its CPU and memory history against its requests.</p>
          </div>

          {(vols.length > 0 || lbs.length > 0) && (
            <div className="grid-2">
              <div className="card">
                <h2>Volumes</h2>
                {vols.length === 0 ? (
                  <Empty>No volume claims.</Empty>
                ) : (
                  <table>
                    <thead>
                      <tr>
                        <th>Claim</th>
                        <th className="num">Size</th>
                        <th>Used by</th>
                        <th className="num">Per month</th>
                      </tr>
                    </thead>
                    <tbody>
                      {vols.map((v) => (
                        <tr key={v.name}>
                          <td>
                            <ResourceLink kind="PersistentVolumeClaim" namespace={v.namespace} name={v.name} />
                          </td>
                          <td className="num">{v.sizeGiB.toFixed(0)} GiB</td>
                          <td>{v.unused ? <StatusBadge status="warning" label="Unused" /> : <span className="mono small">{v.usedBy}</span>}</td>
                          <td className="num">{usd(v.monthly)}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                )}
              </div>
              <div className="card">
                <h2>Load balancers</h2>
                {lbs.length === 0 ? (
                  <Empty>No load balancers.</Empty>
                ) : (
                  <table>
                    <thead>
                      <tr>
                        <th>Service</th>
                        <th className="num">Ready endpoints</th>
                        <th className="num">Per month</th>
                      </tr>
                    </thead>
                    <tbody>
                      {lbs.map((l) => (
                        <tr key={l.name}>
                          <td>
                            <ResourceLink kind="Service" namespace={l.namespace} name={l.name} />
                          </td>
                          <td className="num">{l.unused ? <StatusBadge status="warning" label="none" /> : l.endpoints}</td>
                          <td className="num">{usd(l.monthly)}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                )}
              </div>
            </div>
          )}

          {ops.length > 0 && (
            <div className="card">
              <h2>Savings opportunities in this namespace</h2>
              <OppTable ops={ops} open={openOp} setOpen={setOpenOp} />
            </div>
          )}
          <Notes d={d} />
        </>
      )}
    </FinOpsPage>
  );
}

// ---- Nodes -----------------------------------------------------------------------

export function FinOpsNodes() {
  const state = useFinOps();
  const d = state.data;
  const [open, setOpen] = useState<string>();
  return (
    <FinOpsPage
      title="Node cost and packing"
      subtitle="What each node costs, how full it is, and where capacity is wasted. Packing is the larger of CPU and memory requested, as a share of what the node offers."
      state={state}
    >
      {d && (
        <>
          <div className="stats">
            {d.pools.map((g) => (
              <Stat
                key={g.name}
                label={`${PROVISIONER_LABEL[g.provisioner] ?? "Pool"} ${g.name}`}
                value={usd(g.monthly)}
                tone={g.karpenter?.blocked ? "tone-warning" : ""}
                detail={
                  <>
                    {g.nodes} node{g.nodes === 1 ? "" : "s"}
                    {g.spotNodes ? ` (${g.spotNodes} Spot)` : ""} · average packing {Math.round(g.avgPacking)}% · {usd(g.unallocated)} unallocated
                    {g.provisioner === "karpenter" && <div>{karpenterLine(g.karpenter)}</div>}
                    {g.karpenter?.blocked && <div>Not consolidating: {g.karpenter.blocked}.</div>}
                    {g.instanceTypes.length > 0 && <div className="mono">{g.instanceTypes.join(", ")}</div>}
                  </>
                }
              />
            ))}
          </div>
          <div className="card">
            <table>
              <thead>
                <tr>
                  <th>Node</th>
                  <th>Pool</th>
                  <th>Type</th>
                  <th>Capacity</th>
                  <th className="num">Per month</th>
                  <th className="num">Pods</th>
                  <th>CPU requested</th>
                  <th>Memory requested</th>
                  <th className="num">Unallocated</th>
                  <th>Flags</th>
                </tr>
              </thead>
              <tbody>
                {d.nodes.map((n) => (
                  <Fragment key={n.name}>
                    <tr className="clickable" onClick={() => setOpen(open === n.name ? undefined : n.name)} aria-expanded={open === n.name}>
                      <td>
                        <ResourceLink kind="Node" name={n.name} />
                        {n.role === "control-plane" && <span className="muted small"> control plane</span>}
                      </td>
                      <td>
                        <span className="mono">{n.group}</span>
                        {n.provisioner === "karpenter" && <span className="muted small"> Karpenter</span>}
                      </td>
                      <td className="mono">
                        {n.instanceType || "?"}
                        {n.estimated && <span className="muted" title="Price estimated"> ~</span>}
                      </td>
                      <td>
                        <StatusBadge status={n.spot ? "warning" : "unknown"} label={n.spot ? "Spot" : "On-Demand"} />
                      </td>
                      <td className="num">
                        <strong>{usd(n.monthly)}</strong>
                      </td>
                      <td className="num">{n.pods}</td>
                      <td className="bar-cell">
                        <Pack value={n.cpuAllocatable ? (100 * n.cpuRequested) / n.cpuAllocatable : 0} label={`${cores(n.cpuRequested)} / ${cores(n.cpuAllocatable)}`} />
                      </td>
                      <td className="bar-cell">
                        <Pack value={n.memAllocatableGiB ? (100 * n.memRequestedGiB) / n.memAllocatableGiB : 0} label={`${gib(n.memRequestedGiB)} / ${gib(n.memAllocatableGiB)}`} />
                      </td>
                      <td className="num">{n.role === "control-plane" ? <span className="muted">-</span> : usd(n.unallocated)}</td>
                      <td>
                        {n.flags.map((f) => (
                          <StatusBadge key={f} status={f === "Not ready" ? "critical" : f === "Spot" ? "unknown" : "warning"} label={f} />
                        ))}
                      </td>
                    </tr>
                    {open === n.name && (
                      <tr className="detail">
                        <td colSpan={10}>
                          <div className="finding-detail">
                            <ul className="evidence">
                              <li className="mono">
                                Price: ${n.hourlyPrice.toFixed(4)} per hour{n.listHourly !== n.hourlyPrice ? ` (list $${n.listHourly.toFixed(4)})` : ""} × 730 hours = {usd(n.monthly)} a month
                              </li>
                              <li className="mono">Source: {n.priceSource}</li>
                              <li className="mono">
                                Compute on this node: {usd(n.used)} used, {usd(n.requestedIdle)} requested but idle, {usd(n.unallocated)} unallocated
                              </li>
                              {n.zone && <li className="mono">Zone {n.zone}{n.arch ? ` · ${n.arch}` : ""}</li>}
                            </ul>
                          </div>
                        </td>
                      </tr>
                    )}
                  </Fragment>
                ))}
              </tbody>
            </table>
          </div>
          <p className="muted small">Select a node to see how its price was worked out. Control-plane nodes are a fixed cost and are not counted as idle capacity.</p>
          <Notes d={d} />
        </>
      )}
    </FinOpsPage>
  );
}

function Pack({ value, label }: { value: number; label: string }) {
  const v = Math.max(0, Math.min(100, value));
  return (
    <div title={label}>
      <div className="hbar">
        <div className={v < 30 ? "low" : v > 85 ? "high" : ""} style={{ width: `${v}%` }} />
      </div>
      <div className="muted small">{label}</div>
    </div>
  );
}

// ---- Opportunities -----------------------------------------------------------------

function OppTable({ ops, open, setOpen }: { ops: FinOpsOpportunity[]; open?: string; setOpen: (id?: string) => void }) {
  return (
    <table>
      <thead>
        <tr>
          <th>Priority</th>
          <th>Opportunity</th>
          <th>Resource</th>
          <th className="num">Saves per month</th>
          <th>Risk</th>
          <th>Confidence</th>
        </tr>
      </thead>
      <tbody>
        {ops.map((o) => (
          <Fragment key={o.id}>
            <tr className="clickable" onClick={() => setOpen(open === o.id ? undefined : o.id)} aria-expanded={open === o.id}>
              <td>
                <PriorityBadge p={o.priority} />
              </td>
              <td>
                <strong className="finding-title">{o.title}</strong>
                <div className="muted small">{TYPE_LABEL[o.type] ?? o.type}</div>
              </td>
              <td>
                <span className="muted">{o.resource.kind}</span> {oppResource(o)}
              </td>
              <td className="num">
                <strong>{usd(o.monthlySavings)}</strong>
              </td>
              <td>
                <RiskBadge risk={o.risk} />
              </td>
              <td>{o.confidence}</td>
            </tr>
            {open === o.id && (
              <tr className="detail">
                <td colSpan={6}>
                  <OppDetail o={o} />
                </td>
              </tr>
            )}
          </Fragment>
        ))}
      </tbody>
    </table>
  );
}

export function FinOpsOpportunities() {
  const state = useFinOps();
  const d = state.data;
  const [type, setType] = useState("");
  const [risk, setRisk] = useState("");
  const [prio, setPrio] = useState("");
  const [ns, setNs] = useState("");
  const [q, setQ] = useState("");
  const [open, setOpen] = useState<string | undefined>(() => new URLSearchParams(window.location.search).get("open") ?? undefined);
  const all = d?.opportunities ?? [];
  const rows = all.filter(
    (o) =>
      (!type || o.type === type) &&
      (!risk || o.risk === risk) &&
      (!prio || o.priority === prio) &&
      (!ns || o.namespace === ns) &&
      matches(q, o.title, o.message, o.resource.name, o.resource.namespace, ...o.evidence),
  );
  const types = [...new Set(all.map((o) => o.type))];
  const namespaces = [...new Set(all.map((o) => o.namespace).filter(Boolean))] as string[];
  const shown = rows.reduce((a, o) => a + o.monthlySavings, 0);
  const s = d?.summary;
  return (
    <FinOpsPage
      title="Savings opportunities"
      subtitle="Ranked by priority: how much each could save against how risky and certain it is. Every one shows the evidence behind it. Kurix only recommends; nothing is applied."
      state={state}
      actions={
        <>
          <label className="field">
            <span>Type</span>
            <select value={type} onChange={(e) => setType(e.target.value)}>
              <option value="">All</option>
              {types.map((t) => (
                <option key={t} value={t}>
                  {TYPE_LABEL[t] ?? t}
                </option>
              ))}
            </select>
          </label>
          <label className="field">
            <span>Priority</span>
            <select value={prio} onChange={(e) => setPrio(e.target.value)}>
              <option value="">All</option>
              <option>P1</option>
              <option>P2</option>
              <option>P3</option>
            </select>
          </label>
          <label className="field">
            <span>Risk</span>
            <select value={risk} onChange={(e) => setRisk(e.target.value)}>
              <option value="">All</option>
              <option>Low</option>
              <option>Medium</option>
              <option>High</option>
            </select>
          </label>
          <label className="field">
            <span>Namespace</span>
            <select value={ns} onChange={(e) => setNs(e.target.value)}>
              <option value="">All</option>
              {namespaces.map((n) => (
                <option key={n}>{n}</option>
              ))}
            </select>
          </label>
          <SearchBox value={q} onChange={setQ} placeholder="Resource, evidence…" />
        </>
      }
    >
      {d && s && (
        <>
          <div className="stats">
            <Stat label="Conservative savings" value={usd(s.savingsConservative)} tone="tone-warning" detail="unused resources, idle workloads, and the larger of right-sizing and consolidation" />
            <Stat label="If every one applies" value={usd(s.savingsTotal)} detail="opportunities overlap, so this is an upper bound" />
            <Stat label="P1 / P2 / P3" value={`${all.filter((o) => o.priority === "P1").length} / ${all.filter((o) => o.priority === "P2").length} / ${all.filter((o) => o.priority === "P3").length}`} detail="by savings, risk and confidence" />
            <Stat label="Shown" value={usd(shown)} detail={`${rows.length} of ${all.length} opportunities`} />
          </div>
          <div className="card">
            {rows.length === 0 ? <Empty>{all.length === 0 ? "No savings opportunities found." : "No opportunities match the filters."}</Empty> : <OppTable ops={rows} open={open} setOpen={setOpen} />}
          </div>
          <p className="muted small">
            Priority = savings ÷ risk, weighted by confidence, compared with the cluster's monthly cost. Right-sizing uses the busiest pod's 95th-percentile usage plus headroom (CPU ×1.2, memory ×1.3).
            Spot and Graviton savings assume list prices and cannot see whether your workloads tolerate interruption or your images support Arm.
          </p>
          <Notes d={d} />
        </>
      )}
    </FinOpsPage>
  );
}

// ---- Pricing & settings -----------------------------------------------------------

export function FinOpsPricing() {
  const state = useFinOps();
  const d = state.data;
  const [discount, setDiscount] = useState("0");
  const [spot, setSpot] = useState("0");
  const [overrides, setOverrides] = useState("");
  const [saving, setSaving] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string }>();
  const [loadedFor, setLoadedFor] = useState<string>();
  useEffect(() => {
    if (!d || loadedFor === d.context) return;
    setLoadedFor(d.context);
    setDiscount(String(d.settings.discountPercent || 0));
    setSpot(String(d.settings.spotDiscountPercent || 0));
    setOverrides(overridesText(d.settings.priceOverrides));
  }, [d, loadedFor]);

  const save = async () => {
    const po = parseOverrides(overrides);
    const dv = Number(discount);
    const sv = Number(spot);
    if (po === null) return setMsg({ ok: false, text: "Price overrides: use instance-type=price per hour, e.g. m5.xlarge=0.15, t3.large=0.07." });
    if (!isFinite(dv) || dv < 0 || dv > 90) return setMsg({ ok: false, text: "The discount must be between 0 and 90." });
    if (!isFinite(sv) || sv < 0 || sv > 95) return setMsg({ ok: false, text: "The Spot discount must be between 0 and 95." });
    setSaving(true);
    setMsg(undefined);
    try {
      await saveFinopsSettings({ discountPercent: dv, spotDiscountPercent: sv, priceOverrides: po });
      setMsg({ ok: true, text: "Saved. Costs are recalculated." });
      state.reload();
    } catch (e) {
      setMsg({ ok: false, text: e instanceof Error ? e.message : String(e) });
    } finally {
      setSaving(false);
    }
  };

  const types = useMemo(() => {
    const m = new Map<string, { type: string; count: number; spot: number; list: number; hourly: number; monthly: number; source: string; estimated: boolean }>();
    for (const n of d?.nodes ?? []) {
      const k = `${n.instanceType}|${n.spot}`;
      const v = m.get(k) ?? { type: n.instanceType, count: 0, spot: 0, list: n.listHourly, hourly: n.hourlyPrice, monthly: 0, source: n.priceSource, estimated: !!n.estimated };
      v.count++;
      v.monthly += n.monthly;
      if (n.spot) v.spot++;
      m.set(k, v);
    }
    return [...m.values()];
  }, [d]);

  return (
    <FinOpsPage title="Pricing & settings" subtitle="Where prices come from, and how to bring the estimate closer to what you really pay." state={state}>
      {d && (
        <>
          <div className="grid-2">
            <div className="card">
              <h2>Your rates for {d.context}</h2>
              <div className="card-pad form-grid">
                <label className="field">
                  <span>Discount on On-Demand nodes (%)</span>
                  <input type="number" min={0} max={90} step={1} value={discount} onChange={(e) => setDiscount(e.target.value)} />
                  <small className="muted">A blended rate for Savings Plans, Reserved Instances or an enterprise discount. Not applied to Spot.</small>
                </label>
                <label className="field">
                  <span>Spot discount when no live Spot price is known (%)</span>
                  <input type="number" min={0} max={95} step={1} value={spot} onChange={(e) => setSpot(e.target.value)} />
                  <small className="muted">0 uses the default: 65% below On-Demand on AWS, 70% on Azure.</small>
                </label>
                <label className="field">
                  <span>Hourly price overrides</span>
                  <input type="text" value={overrides} placeholder="m5.xlarge=0.15, Standard_D4as_v4=0.17" onChange={(e) => setOverrides(e.target.value)} />
                  <small className="muted">For instance types or regions Kurix has no price for. List price per hour in USD.</small>
                </label>
                <div className="row">
                  <button type="button" className="btn btn-primary" onClick={save} disabled={saving}>
                    {saving ? "Saving…" : "Save"}
                  </button>
                  {msg && <span className={msg.ok ? "small ok-text" : "small err-text"}>{msg.text}</span>}
                </div>
                <p className="muted small">Saved in a small file on this machine (finops.json in the Kurix home folder). Nothing is written to the cluster.</p>
              </div>
            </div>
            <div className="card">
              <h2>Where prices come from</h2>
              <ul className="card-pad plain-list">
                {d.pricing.sources.length === 0 && <li className="muted">No node prices (no nodes).</li>}
                {d.pricing.sources.map((s) => (
                  <li key={s}>{s}</li>
                ))}
              </ul>
              <h2>What the estimate includes</h2>
              <ul className="card-pad plain-list">
                <li>Node compute at list price × 730 hours, shared between pods by what they request (half CPU, half memory).</li>
                <li>Volume claims by size and storage class; load balancer Services by the hourly base charge.</li>
                <li>The EKS control plane fee, when the cluster is EKS.</li>
              </ul>
              <h2>What it leaves out</h2>
              <ul className="card-pad plain-list">
                <li>Data transfer, NAT gateways, node root volumes, snapshots, container registry, logging and other services.</li>
                <li>Real billing data: Cost Explorer / CUR and Azure Cost Management are planned as a later addition, to compare this estimate with the bill.</li>
              </ul>
            </div>
          </div>

          <div className="card">
            <h2>Node prices in use</h2>
            <table>
              <thead>
                <tr>
                  <th>Instance type</th>
                  <th className="num">Nodes</th>
                  <th>Capacity</th>
                  <th className="num">List per hour</th>
                  <th className="num">Used per hour</th>
                  <th className="num">Per month</th>
                  <th>Source</th>
                </tr>
              </thead>
              <tbody>
                {types.map((t) => (
                  <tr key={`${t.type}|${t.spot}`}>
                    <td className="mono">{t.type || "?"}</td>
                    <td className="num">{t.count}</td>
                    <td>{t.spot ? "Spot" : "On-Demand"}</td>
                    <td className="num">${t.list.toFixed(4)}</td>
                    <td className="num">${t.hourly.toFixed(4)}</td>
                    <td className="num">{usd(t.monthly)}</td>
                    <td className="muted small">
                      {t.source}
                      {t.estimated && " (estimate)"}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <Notes d={d} />
        </>
      )}
    </FinOpsPage>
  );
}
