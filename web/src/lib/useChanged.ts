import { useEffect, useRef, useState } from "react";
import { changedKeys } from "./diff";

/**
 * Returns the keys of rows whose signature (e.g. status + restarts) changed
 * since the previous data, so the UI can briefly highlight them. Rows seen
 * for the first time are not highlighted on the initial load, only later.
 */
export function useChanged<T>(rows: T[] | undefined, key: (r: T) => string, signature: (r: T) => string, holdMs = 2500): Set<string> {
  const prev = useRef<Map<string, string> | undefined>(undefined);
  const [changed, setChanged] = useState<Set<string>>(new Set());

  useEffect(() => {
    if (!rows) return;
    const next = new Map(rows.map((r) => [key(r), signature(r)]));
    const before = prev.current;
    prev.current = next;
    if (!before) return; // first load
    const diff = changedKeys(before, next);
    if (diff.size === 0) return;
    setChanged(diff);
    const t = window.setTimeout(() => setChanged(new Set()), holdMs);
    return () => window.clearTimeout(t);
    // key/signature are expected to be stable in behaviour; rows drive updates.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rows]);

  return changed;
}
