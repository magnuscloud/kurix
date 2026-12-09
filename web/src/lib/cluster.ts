// Which cluster the UI is showing. Switching bumps the generation, which
// clears cached views and makes every useApi hook fetch again, with no
// page reload.
import { useSyncExternalStore } from "react";
import { clearShared } from "./api";

let generation = 0;
const listeners = new Set<() => void>();

export function clusterGeneration(): number {
  return generation;
}

export function clusterSwitched() {
  generation += 1;
  clearShared();
  clearViewCache();
  for (const l of listeners) l();
}

export function useClusterGeneration(): number {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
    () => generation,
  );
}

// Last data per view, so going back to a page shows it instantly while it
// refreshes in the background.
const views = new Map<string, unknown>();
const MAX_VIEWS = 100;

export function viewCacheGet<T>(key: string): T | undefined {
  return views.get(key) as T | undefined;
}

export function viewCacheSet(key: string, v: unknown) {
  views.delete(key);
  views.set(key, v);
  if (views.size > MAX_VIEWS) views.delete(views.keys().next().value as string);
}

export function clearViewCache() {
  views.clear();
}
