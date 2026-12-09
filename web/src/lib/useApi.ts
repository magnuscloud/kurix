import { useCallback, useEffect, useRef, useState } from "react";
import { useLive, useLiveTick, type LiveKind } from "./live";

export interface ApiState<T> {
  data: T | undefined;
  error: string | undefined;
  loading: boolean;
  refreshedAt: Date | undefined;
  reload: () => void;
}

/**
 * Fetches data with `fn`, re-fetching whenever `deps` change, whenever the
 * cluster reports a change to one of `liveKinds`, and on a fixed interval as
 * a fallback (slower while live updates are connected).
 */
export function useApi<T>(
  fn: (signal: AbortSignal) => Promise<T>,
  deps: unknown[],
  intervalMs = 30_000,
  liveKinds?: LiveKind[],
): ApiState<T> {
  const { connected } = useLive();
  const liveTick = useLiveTick(liveKinds);
  const [data, setData] = useState<T>();
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(true);
  const [refreshedAt, setRefreshedAt] = useState<Date>();
  const [tick, setTick] = useState(0);
  const fnRef = useRef(fn);
  fnRef.current = fn;

  const reload = useCallback(() => setTick((t) => t + 1), []);

  useEffect(() => {
    const ctrl = new AbortController();
    setLoading(true);
    fnRef
      .current(ctrl.signal)
      .then((d) => {
        setData(d);
        setError(undefined);
        setRefreshedAt(new Date());
      })
      .catch((e: unknown) => {
        if (ctrl.signal.aborted) return;
        setError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setLoading(false);
      });
    return () => ctrl.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, tick, liveTick]);

  const every = connected && liveKinds?.length ? Math.max(intervalMs, 120_000) : intervalMs;
  useEffect(() => {
    if (!every) return;
    const id = window.setInterval(reload, every);
    return () => window.clearInterval(id);
  }, [every, reload]);

  return { data, error, loading, refreshedAt, reload };
}
