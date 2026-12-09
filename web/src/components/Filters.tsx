import { useSearchParams } from "react-router-dom";
import { api } from "../lib/api";
import { useApi } from "../lib/useApi";

/** Namespace filter persisted in the URL (?ns=) so views are shareable. */
export function useNamespace(): [string, (ns: string) => void] {
  const [params, setParams] = useSearchParams();
  const ns = params.get("ns") ?? "";
  const set = (v: string) => {
    const next = new URLSearchParams(params);
    if (v) next.set("ns", v);
    else next.delete("ns");
    setParams(next, { replace: true });
  };
  return [ns, set];
}

export function NamespaceSelect() {
  const [ns, setNs] = useNamespace();
  const { data } = useApi((s) => api.health(s), [], 120_000);
  const names = data?.namespaces.map((n) => n.name) ?? (ns ? [ns] : []);
  return (
    <label className="field">
      <span>Namespace</span>
      <select value={ns} onChange={(e) => setNs(e.target.value)}>
        <option value="">All namespaces</option>
        {names.map((n) => (
          <option key={n} value={n}>
            {n}
          </option>
        ))}
      </select>
    </label>
  );
}

export function SearchBox({ value, onChange, placeholder }: { value: string; onChange: (v: string) => void; placeholder?: string }) {
  return (
    <label className="field">
      <span>Search</span>
      <input type="search" value={value} placeholder={placeholder ?? "Filter…"} onChange={(e) => onChange(e.target.value)} />
    </label>
  );
}
