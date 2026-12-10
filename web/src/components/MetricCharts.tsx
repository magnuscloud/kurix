import { useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { api } from "../lib/api";
import {
  RANGES,
  domain,
  formatValue,
  linePath,
  metricsFor,
  nearLimit,
  nearest,
  type MetricChart,
  type MetricRange,
  type MetricSeries,
  type MetricTarget,
  type MetricUnavailable,
} from "../lib/metrics";
import type { UsageRow } from "../lib/types";
import { useApi } from "../lib/useApi";

const COLORS = ["#2563eb", "#0f766e", "#9333ea", "#c2410c", "#0891b2", "#be185d", "#4d7c0f", "#475569"];

const TITLES: Record<string, string> = { cpu: "CPU", memory: "Memory", network: "Network", disk: "Disk", restarts: "Restarts" };

/**
 * History charts (CPU, memory, network, restarts) for a node, pod, workload
 * or namespace, drawn from the cluster's Prometheus. Each chart loads only
 * when scrolled into view, and only the range the person picked.
 */
export function MetricCharts({ target, fallbackNamespace }: { target: MetricTarget; fallbackNamespace?: string }) {
  const [range, setRange] = useState<MetricRange>("1h");
  const status = useApi((s) => api.metricsStatus(s), [], 120_000);
  const st = status.data;
  return (
    <div className="metrics">
      <div className="metrics-head">
        <div className="seg" role="group" aria-label="Time range">
          {RANGES.map((r) => (
            <button key={r} type="button" className={r === range ? "active" : ""} aria-pressed={r === range} onClick={() => setRange(r)}>
              Last {r}
            </button>
          ))}
        </div>
        {st?.available && (
          <span className="muted small">
            From Prometheus <code>{st.target}</code>
            {st.configured ? " (chosen on the Clusters page)" : ""}
          </span>
        )}
      </div>
      {st && !st.available ? (
        <NoPrometheus reason={st.reason} target={target} fallbackNamespace={fallbackNamespace} />
      ) : (
        <div className="metrics-grid">
          {metricsFor(target.scope).map((m) => (
            <LazyChart key={m} target={target} metric={m} range={range} />
          ))}
        </div>
      )}
    </div>
  );
}

/** Mounts its chart (and so asks Prometheus) once it is near the screen. */
function LazyChart(props: { target: MetricTarget; metric: string; range: MetricRange }) {
  const ref = useRef<HTMLDivElement>(null);
  const [seen, setSeen] = useState(typeof IntersectionObserver === "undefined");
  useEffect(() => {
    if (seen || !ref.current) return;
    const io = new IntersectionObserver(
      (es) => {
        if (es.some((e) => e.isIntersecting)) {
          setSeen(true);
          io.disconnect();
        }
      },
      { rootMargin: "200px" },
    );
    io.observe(ref.current);
    return () => io.disconnect();
  }, [seen]);
  return <div ref={ref}>{seen ? <ChartCard {...props} /> : <div className="chart-card chart-wait"><h3>{TITLES[props.metric]}</h3></div>}</div>;
}

function isUnavailable(d: MetricChart | MetricUnavailable): d is MetricUnavailable {
  return "unavailable" in d;
}

function ChartCard({ target, metric, range }: { target: MetricTarget; metric: string; range: MetricRange }) {
  const q = useApi((s) => api.metricsChart(target, metric, range, s), [JSON.stringify(target), metric, range], 120_000);
  const d = q.data;
  return (
    <div className="chart-card">
      <h3>
        {TITLES[metric] ?? metric}
        {q.loading && <span className="muted small"> loading…</span>}
      </h3>
      {q.error && <p className="error small">{q.error}</p>}
      {d && isUnavailable(d) && <p className="muted small">{d.unavailable}</p>}
      {d && !isUnavailable(d) && <Chart chart={d} />}
      {!d && !q.error && <div className="chart-skel" />}
    </div>
  );
}

const H = 190;
const M = { l: 70, r: 10, t: 8, b: 22 };

function useWidth<T extends HTMLElement>(): [React.RefObject<T | null>, number] {
  const ref = useRef<T>(null);
  const [w, setW] = useState(520);
  useEffect(() => {
    if (!ref.current || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(([e]) => setW(Math.max(260, Math.floor(e.contentRect.width))));
    ro.observe(ref.current);
    return () => ro.disconnect();
  }, []);
  return [ref, w];
}

/** One line chart in SVG: data lines, dashed request/limit/capacity lines and a hover read-out. */
export function Chart({ chart }: { chart: MetricChart }) {
  const [ref, W] = useWidth<HTMLDivElement>();
  const [hover, setHover] = useState<number>();
  const dom = domain(chart.series, chart.unit);
  const sx = (t: number) => M.l + ((t - dom.x0) / (dom.x1 - dom.x0)) * (W - M.l - M.r);
  const sy = (v: number) => H - M.b - (v / dom.y1) * (H - M.t - M.b);
  const data = chart.series.filter((s) => !s.kind);
  const refs = chart.series.filter((s) => s.kind);
  const colorOf = (s: MetricSeries) => (s.kind === "limit" ? "var(--critical)" : s.kind === "request" ? "var(--warning)" : s.kind ? "var(--muted)" : COLORS[data.indexOf(s) % COLORS.length]);
  const gap = chart.step * 3;
  const near = nearLimit(chart);
  const nx = Math.min(5, Math.max(2, Math.floor(W / 110)));
  const xTicks = Array.from({ length: nx }, (_, i) => dom.x0 + ((dom.x1 - dom.x0) * i) / (nx - 1));
  const fmtTime = (t: number) => {
    const d = new Date(t * 1000);
    const hm = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
    return chart.range === "24h" ? `${d.toLocaleDateString([], { day: "numeric", month: "short" })} ${hm}` : hm;
  };
  const hoverT = hover === undefined ? undefined : dom.x0 + ((hover - M.l) / (W - M.l - M.r)) * (dom.x1 - dom.x0);

  if (data.length === 0) return <p className="muted small">{chart.note ?? "No data in this period."}</p>;
  return (
    <div ref={ref} className="chart">
      <svg
        width={W}
        height={H}
        role="img"
        aria-label={`${chart.title} over the last ${chart.range}`}
        onMouseMove={(e) => {
          const r = e.currentTarget.getBoundingClientRect();
          const x = e.clientX - r.left;
          setHover(x >= M.l && x <= W - M.r ? x : undefined);
        }}
        onMouseLeave={() => setHover(undefined)}
      >
        {dom.ticks.map((v) => (
          <g key={v}>
            <line x1={M.l} x2={W - M.r} y1={sy(v)} y2={sy(v)} className="grid" />
            <text x={M.l - 6} y={sy(v) + 4} textAnchor="end" className="axis">
              {formatValue(chart.unit, v)}
            </text>
          </g>
        ))}
        {xTicks.map((t, i) => (
          <text key={i} x={sx(t)} y={H - 6} textAnchor={i === 0 ? "start" : i === xTicks.length - 1 ? "end" : "middle"} className="axis">
            {fmtTime(t)}
          </text>
        ))}
        {refs.map((s) => (
          <path key={s.kind + s.name} d={linePath(s.points, sx, sy, gap)} className={`refline ref-${s.kind}`} stroke={colorOf(s)} fill="none" />
        ))}
        {data.map((s) => (
          <path key={s.name} d={linePath(s.points, sx, sy, gap)} stroke={colorOf(s)} fill="none" strokeWidth={s.name === "total" ? 1.5 : 1.75} strokeDasharray={s.name === "total" ? "1 0" : undefined} />
        ))}
        {hover !== undefined && <line x1={hover} x2={hover} y1={M.t} y2={H - M.b} className="cursor" />}
      </svg>
      {hoverT !== undefined && (
        <div className="chart-tip" style={{ left: Math.min(Math.max(hover ?? 0, 90), W - 90) }}>
          <div className="muted">{fmtTime(hoverT)}</div>
          {chart.series.map((s) => {
            const p = nearest(s.points, hoverT, chart.step);
            return p ? (
              <div key={(s.kind ?? "") + s.name}>
                <span className="swatch" style={{ background: colorOf(s) }} /> {s.kind ? `${s.name}` : s.name}: <strong>{formatValue(chart.unit, p[1])}</strong>
              </div>
            ) : null;
          })}
        </div>
      )}
      <div className="chart-legend">
        {chart.series.map((s) => (
          <span key={(s.kind ?? "") + s.name}>
            <span className={`swatch${s.kind ? " dash" : ""}`} style={{ background: s.kind ? "transparent" : colorOf(s), borderColor: colorOf(s) }} /> {s.name}
          </span>
        ))}
      </div>
      {near && near.ratio >= 0.9 && (
        <p className="small chart-warn">
          {near.series} reached {Math.round(near.ratio * 100)}% of its limit in this period.
        </p>
      )}
      {chart.note && <p className="muted small">{chart.note}</p>}
    </div>
  );
}

/** No Prometheus: say so, and show current values from metrics-server when it can. */
function NoPrometheus({ reason, target, fallbackNamespace }: { reason?: string; target: MetricTarget; fallbackNamespace?: string }) {
  const ns = target.scope === "pod" || target.scope === "namespace" ? (target.namespace ?? fallbackNamespace) : undefined;
  return (
    <div className="card metrics-none">
      <h3>No history charts for this cluster</h3>
      <p className="small">{reason ?? "Prometheus was not found."}</p>
      <p className="muted small">
        Kurix looks for a Prometheus service (kube-prometheus-stack, prometheus-server and similar) and reads it through the Kubernetes API. If yours has an unusual name, choose it under{" "}
        <Link to="/clusters">Clusters → Configure</Link>.
      </p>
      {ns && <Current namespace={ns} pod={target.scope === "pod" ? target.name : undefined} />}
    </div>
  );
}

function Current({ namespace, pod }: { namespace: string; pod?: string }) {
  const u = useApi((s) => api.nsUsage(namespace, s), [namespace], 60_000);
  const rows: UsageRow[] = (u.data?.rows ?? []).filter((r) => !pod || r.pod === pod);
  if (!u.data) return null;
  if (!u.data.available) return <p className="muted small">Current usage is not available either: {u.data.reason}</p>;
  if (rows.length === 0) return <p className="muted small">metrics-server reports no usage for this.</p>;
  return (
    <>
      <h3>Right now (metrics-server, no history)</h3>
      <table>
        <thead>
          <tr>
            <th>{pod ? "Container" : "Pod / container"}</th>
            <th className="num">CPU</th>
            <th className="num">CPU limit</th>
            <th className="num">Memory</th>
            <th className="num">Memory limit</th>
          </tr>
        </thead>
        <tbody>
          {rows.slice(0, 30).map((r) => (
            <tr key={`${r.pod}/${r.container}`}>
              <td className="mono">{pod ? r.container : `${r.pod} / ${r.container}`}</td>
              <td className="num">{formatValue("cores", r.cpuMilli / 1000)}</td>
              <td className="num">{r.cpuLimitMilli ? formatValue("cores", r.cpuLimitMilli / 1000) : "-"}</td>
              <td className="num">{formatValue("bytes", r.memBytes)}</td>
              <td className="num">{r.memLimitBytes ? formatValue("bytes", r.memLimitBytes) : "-"}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </>
  );
}
