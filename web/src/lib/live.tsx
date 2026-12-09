import {
  createContext,
  useContext,
  useEffect,
  useState,
  type ReactNode,
} from "react";

export type LiveKind =
  | "nodes"
  | "pods"
  | "deployments"
  | "events"
  | "jobs"
  | "volumes";

interface LiveState {
  /** True while the change stream from the engine is open. */
  connected: boolean;
  /** Per-kind counters, bumped whenever that kind changes in the cluster. */
  ticks: Record<LiveKind, number>;
}

const initial: LiveState = {
  connected: false,
  ticks: { nodes: 0, pods: 0, deployments: 0, events: 0, jobs: 0, volumes: 0 },
};
const LiveContext = createContext<LiveState>(initial);

/**
 * Subscribes to /api/v1/watch (Server-Sent Events). The stream carries only
 * "these kinds changed" hints; views then re-fetch their data. EventSource
 * reconnects by itself if the connection drops.
 */
export function LiveProvider({
  enabled,
  children,
}: {
  enabled: boolean;
  children: ReactNode;
}) {
  const [state, setState] = useState<LiveState>(initial);

  useEffect(() => {
    if (!enabled || typeof EventSource === "undefined") return;
    const es = new EventSource("/api/v1/watch");
    es.onopen = () => setState((s) => ({ ...s, connected: true }));
    es.onerror = () => setState((s) => ({ ...s, connected: false }));
    es.addEventListener("change", (e) => {
      let kinds: LiveKind[] = [];
      try {
        kinds = (
          JSON.parse((e as MessageEvent<string>).data) as { kinds: LiveKind[] }
        ).kinds;
      } catch {
        return;
      }
      setState((s) => {
        const ticks = { ...s.ticks };
        for (const k of kinds) if (k in ticks) ticks[k] += 1;
        return { connected: true, ticks };
      });
    });
    return () => {
      es.close();
      setState((s) => ({ ...s, connected: false }));
    };
  }, [enabled]);

  return <LiveContext.Provider value={state}>{children}</LiveContext.Provider>;
}

export function useLive(): LiveState {
  return useContext(LiveContext);
}

/** Sum of change counters for the given kinds; use it as an effect dependency. */
export function useLiveTick(kinds: LiveKind[] | undefined): number {
  const { ticks } = useLive();
  return (kinds ?? []).reduce((n, k) => n + ticks[k], 0);
}
