import { useCallback, useEffect, useRef, useState } from "react";
import { useClusterGeneration, viewCacheGet, viewCacheSet } from "./cluster";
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
 *
 * The last result for the same call is shown immediately (stale while it
 * revalidates), so moving between pages feels instant.
 */
export function useApi<T>(
  fn: (signal: AbortSignal) => Promise<T>,
  deps: unknown[],
  intervalMs = 30_000,
  liveKinds?: LiveKind[],
): ApiState<T> {
  const { connected } = useLive();
  const rawTick = useLiveTick(liveKinds);
  // Live changes arrive in bursts (a rollout touches dozens of pods): re-fetch
  // once the burst settles, not for every one.
  const [liveTick, setLiveTick] = useState(rawTick);
  useEffect(() => {
    if (rawTick === liveTick) return;
    const id = window.setTimeout(() => setLiveTick(rawTick), 1_500);
    return () => window.clearTimeout(id);
  }, [rawTick, liveTick]);
  const gen = useClusterGeneration();
  const key = `${gen}|${fn.toString()}|${JSON.stringify(deps)}`;
  const [data, setData] = useState<T | undefined>(() => viewCacheGet<T>(key));
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(
    () => viewCacheGet<T>(key) === undefined,
  );
  const keyRef = useRef(key);
  const [refreshedAt, setRefreshedAt] = useState<Date>();
  const [tick, setTick] = useState(0);
  const fnRef = useRef(fn);
  fnRef.current = fn;

  const reload = useCallback(() => setTick((t) => t + 1), []);

  useEffect(() => {
    // A different query (or cluster): show its cached result at once.
    if (keyRef.current !== key) {
      keyRef.current = key;
      setData(viewCacheGet<T>(key));
    }
  }, [key]);

  useEffect(() => {
    const ctrl = new AbortController();
    const k = key;
    setLoading(true);
    fnRef
      .current(ctrl.signal)
      .then((d) => {
        viewCacheSet(k, d);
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
  }, [...deps, tick, liveTick, gen]);

  // Asked to refresh while saved data is on screen, until live data arrives.
  useEffect(() => {
    window.addEventListener("kurix:refresh", reload);
    return () => window.removeEventListener("kurix:refresh", reload);
  }, [reload]);

  // Automatic refreshes are at most once a minute (a page's Refresh button
  // gets fresh data on demand); only deliberate fast polls, such as watching a
  // scan or a tunnel open, run quicker.
  const floor = intervalMs > 5_000 ? Math.max(intervalMs, 60_000) : intervalMs;
  const every =
    connected && liveKinds?.length ? Math.max(floor, 120_000) : floor;
  useEffect(() => {
    if (!every) return;
    const id = window.setInterval(reload, every);
    return () => window.clearInterval(id);
  }, [every, reload]);

  return { data, error, loading, refreshedAt, reload };
}
