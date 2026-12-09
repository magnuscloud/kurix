import { useState } from "react";
import { prefetchViews, setup } from "../lib/api";
import { clusterSwitched } from "../lib/cluster";
import { useApi } from "../lib/useApi";

/** Topbar picker for the kubeconfig context Kurix is connected to. */
export function ContextSwitcher({ active }: { active?: string }) {
  const { data } = useApi((s) => setup.contexts(s), [active], 60_000);
  const [busy, setBusy] = useState<string>();
  const [error, setError] = useState<string>();
  const contexts = data?.contexts ?? [];
  if (contexts.length === 0) return null;

  const pick = async (name: string) => {
    setError(undefined);
    setBusy(name);
    try {
      await setup.connect(name);
      // Re-fetch every view for the new cluster in place, no page reload.
      clusterSwitched();
      prefetchViews();
      setBusy(undefined);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setBusy(undefined);
    }
  };

  return (
    <span className="ctx-switch">
      <select
        aria-label="Cluster context"
        value={busy ?? active ?? ""}
        disabled={!!busy}
        onChange={(e) => void pick(e.target.value)}
        title={error}
      >
        {!active && <option value="">Pick a cluster…</option>}
        {contexts.map((c) => (
          <option key={c.name} value={c.name}>
            {c.name}
            {c.access === "ssm" ? " (SSM tunnel)" : ""}
          </option>
        ))}
      </select>
      {busy && (
        <span className="muted small">
          Connecting
          {contexts.find((c) => c.name === busy)?.access === "ssm"
            ? " through the SSM tunnel"
            : ""}
          …
        </span>
      )}
      {error && (
        <span className="ctx-error" role="alert">
          {error}
        </span>
      )}
    </span>
  );
}
