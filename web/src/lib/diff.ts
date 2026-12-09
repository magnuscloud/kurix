/** Keys whose signature differs between two snapshots (new keys count as changed). */
export function changedKeys(before: Map<string, string>, after: Map<string, string>): Set<string> {
  const out = new Set<string>();
  for (const [k, sig] of after) if (before.get(k) !== sig) out.add(k);
  return out;
}
