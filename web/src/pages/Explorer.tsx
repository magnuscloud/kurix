import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { NamespaceSelect, useNamespace } from "../components/Filters";
import { Empty, Page } from "../components/Page";
import { ApiError, api, objectPath } from "../lib/api";
import { cellText, cellTone, groupTypes, visibleColumns } from "../lib/explore";
import { useApi } from "../lib/useApi";
import type { ExploreRow, ExploreTable, ResourceType } from "../lib/types";

/**
 * A k9s-style browser for every resource type the cluster serves, custom
 * resources included. Lists are paged and read lazily; nothing here changes
 * the cluster.
 */
export function Explorer() {
  const { type: param } = useParams();
  const typeId = param ?? "pods";
  const navigate = useNavigate();
  const [ns] = useNamespace();
  const types = useApi((s) => api.exploreTypes(s), [], 120_000);
  const current = types.data?.find((t) => t.id === typeId);
  const [filter, setFilter] = useState("");
  const [input, setInput] = useState("");
  const [q, setQ] = useState("");
  const [wide, setWide] = useState(false);
  const [table, setTable] = useState<ExploreTable>();
  const [rows, setRows] = useState<ExploreRow[]>([]);
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(true);
  const [more, setMore] = useState(false);
  const [refreshedAt, setRefreshedAt] = useState<Date>();
  const seq = useRef(0);

  // The search is sent to the server (which reads further pages to find
  // matches), so wait for the typing to pause.
  useEffect(() => {
    const id = window.setTimeout(() => setQ(input), 350);
    return () => window.clearTimeout(id);
  }, [input]);
  useEffect(() => setInput(""), [typeId]);

  const namespaced = current?.namespaced ?? true;
  const nsParam = namespaced ? ns : "";

  const load = useCallback(
    (quiet = false) => {
      const mine = ++seq.current;
      if (!quiet) setLoading(true);
      api
        .exploreList({ type: typeId, namespace: nsParam, q })
        .then((t) => {
          if (mine !== seq.current) return;
          setTable(t);
          setRows(t.rows);
          setError(undefined);
          setRefreshedAt(new Date());
        })
        .catch((e: Error) => {
          if (mine !== seq.current) return;
          setError(e.message);
          setTable(undefined);
          setRows([]);
        })
        .finally(() => mine === seq.current && setLoading(false));
    },
    [typeId, nsParam, q],
  );

  useEffect(() => {
    load();
  }, [load]);
  // Keep a single loaded page fresh. Once more pages are loaded the list is
  // left alone (refreshing would throw them away).
  const paged = rows.length > (table?.rows.length ?? 0);
  useEffect(() => {
    if (paged || error) return;
    const id = window.setInterval(() => load(true), 30_000);
    return () => window.clearInterval(id);
  }, [load, paged, error]);

  const loadMore = () => {
    if (!table?.continue) return;
    const mine = seq.current;
    setMore(true);
    api
      .exploreList({ type: typeId, namespace: nsParam, q, continue: table.continue })
      .then((t) => {
        if (mine !== seq.current) return;
        setRows((r) => [...r, ...t.rows]);
        setTable({ ...t, scanned: (table.scanned ?? 0) + t.scanned });
      })
      .catch((e: Error) => {
        if (e instanceof ApiError && e.status === 410) load(); // token expired
        else setError(e.message);
      })
      .finally(() => setMore(false));
  };

  const cols = useMemo(
    () => (table ? visibleColumns(table.columns, wide) : []),
    [table, wide],
  );
  const hasWide = !!table?.columns.some((c) => c.priority);
  const showNs = namespaced && !nsParam && rows.some((r) => r.namespace);
  const groups = useMemo(() => groupTypes(types.data ?? [], filter), [types.data, filter]);

  return (
    <Page
      title={current ? current.kind : "Explorer"}
      subtitle={
        current
          ? `${current.id}${current.custom ? " · custom resource" : ""}${current.namespaced ? "" : " · cluster-scoped"}`
          : "Every resource type the cluster serves"
      }
      loading={loading}
      error={error}
      refreshedAt={refreshedAt}
      onRefresh={() => load()}
      actions={
        <>
          {namespaced && <NamespaceSelect />}
          <label className="field">
            <span>Search</span>
            <input
              type="search"
              value={input}
              placeholder="Name, status, any column…"
              onChange={(e) => setInput(e.target.value)}
            />
          </label>
          {hasWide && (
            <label className="check">
              <input type="checkbox" checked={wide} onChange={(e) => setWide(e.target.checked)} /> Wide
            </label>
          )}
        </>
      }
    >
      <div className="explorer">
        <aside className="type-list card" aria-label="Resource types">
          <input
            type="search"
            className="type-filter"
            placeholder="Find a type (pod, deploy, cert…)"
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            onKeyDown={(e) => {
              const first = groups[0]?.types[0];
              if (e.key === "Enter" && first) navigate(`/explore/${first.id}`);
            }}
          />
          {types.error && <p className="muted small">{types.error}</p>}
          {groups.map((g) => (
            <TypeGroup key={g.title} title={g.title} custom={g.custom} types={g.types} active={typeId} open={!!filter || !g.custom || g.types.some((t) => t.id === typeId)} />
          ))}
          {types.data && groups.length === 0 && <p className="muted small">No type matches.</p>}
        </aside>
        <div className="explorer-main">
          <div className="card">
            {!loading && !error && rows.length === 0 ? (
              <Empty>{q ? `Nothing matches “${q}”.` : `No ${current?.resource ?? typeId} found.`}</Empty>
            ) : (
              <table>
                <thead>
                  <tr>
                    {showNs && <th>Namespace</th>}
                    {cols.map(({ col }) => (
                      <th key={col.name}>{col.name}</th>
                    ))}
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {rows.map((r) => (
                    <tr key={`${r.namespace ?? ""}/${r.name}`}>
                      {showNs && <td>{r.namespace}</td>}
                      {cols.map(({ col, index }, ci) => {
                        const v = r.cells[index];
                        if (ci === 0) {
                          return (
                            <td key={col.name} className="mono">
                              <Link to={objectPath(typeId, r.namespace, r.name)}>{cellText(v) || r.name}</Link>
                            </td>
                          );
                        }
                        const tone = cellTone(col.name, v);
                        return (
                          <td key={col.name} className={`${tone ? `tone-text-${tone}` : ""}${col.type === "integer" ? " num" : ""}`} title={cellText(v)}>
                            {cellText(v)}
                          </td>
                        );
                      })}
                      <td className="row-actions">
                        <Link to={objectPath(typeId, r.namespace, r.name, "yaml")}>YAML</Link>
                        {current?.kind === "Pod" && !current.group && (
                          <Link to={objectPath(typeId, r.namespace, r.name, "logs")}>Logs</Link>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
          {table && (
            <p className="muted small explorer-foot">
              {rows.length.toLocaleString()} shown
              {q && table.scanned > rows.length ? ` (searched ${table.scanned.toLocaleString()})` : ""}
              {table.remaining ? ` · about ${table.remaining.toLocaleString()} more` : ""}
              {table.continue && (
                <>
                  {" · "}
                  <button type="button" className="btn btn-small" onClick={loadMore} disabled={more}>
                    {more ? "Loading…" : q ? "Search further" : "Load more"}
                  </button>
                </>
              )}
            </p>
          )}
          {types.data && !current && (
            <div className="alert" role="alert">
              This cluster does not serve “{typeId}”. Pick a type from the list.
            </div>
          )}
        </div>
      </div>
    </Page>
  );
}

function TypeGroup({
  title,
  custom,
  types,
  active,
  open,
}: {
  title: string;
  custom: boolean;
  types: ResourceType[];
  active: string;
  open: boolean;
}) {
  return (
    <details open={open}>
      <summary>
        {custom ? title : "Built-in types"} <span className="muted">({types.length})</span>
      </summary>
      <ul>
        {types.map((t) => (
          <li key={t.id}>
            <Link to={`/explore/${t.id}`} className={t.id === active ? "active" : ""} title={`${t.id} (${t.group || "core"}/${t.version})`}>
              {t.resource}
              {!custom && t.group && <span className="muted"> · {t.group}</span>}
            </Link>
          </li>
        ))}
      </ul>
    </details>
  );
}
