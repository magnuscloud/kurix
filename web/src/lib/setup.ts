// Pure helpers for the Connect AWS page, kept out of the components so
// they can be unit tested.
import type { Access, Bastion, Cluster, Selection } from "./types";

/** Regions people commonly run IAM Identity Center in, for the picker. */
export const COMMON_REGIONS = [
  "us-east-1",
  "us-east-2",
  "us-west-2",
  "ca-central-1",
  "eu-west-1",
  "eu-west-2",
  "eu-central-1",
  "eu-north-1",
  "ap-south-1",
  "ap-southeast-1",
  "ap-southeast-2",
  "ap-northeast-1",
  "sa-east-1",
];

/** Splits "eu-west-1, us-east-1 ap-south-1" into a clean list. */
export function parseRegions(text: string): string[] {
  const out: string[] = [];
  for (const r of text.split(/[\s,;]+/)) {
    const v = r.trim().toLowerCase();
    if (v && !out.includes(v)) out.push(v);
  }
  return out;
}

export function looksLikeRegion(r: string): boolean {
  return /^[a-z]{2}(-gov|-iso[a-z]*)?-[a-z]+-\d$/.test(r);
}

export function looksLikeStartUrl(u: string): boolean {
  try {
    const url = new URL(u.trim());
    return url.protocol === "https:" && !!url.host;
  } catch {
    return false;
  }
}

/** Short description of how the API endpoint is exposed. */
export function endpointLabel(c: Cluster): { label: string; tone: "healthy" | "warning" | "unknown" } {
  const open = c.publicAccess && (!c.publicCidrs?.length || c.publicCidrs.includes("0.0.0.0/0"));
  if (open) return { label: c.privateAccess ? "Public + private" : "Public", tone: "healthy" };
  if (c.publicAccess) return { label: c.privateAccess ? "Public (limited) + private" : "Public (limited)", tone: "warning" };
  if (c.privateAccess) return { label: "Private", tone: "unknown" };
  return { label: "None", tone: "warning" };
}

export function accessLabel(a: Access | undefined): string {
  switch (a) {
    case "direct":
      return "Direct";
    case "ssm":
      return "SSM tunnel";
    default:
      return "Not reachable";
  }
}

export function bastionLabel(b: Bastion): string {
  const name = b.name ? `${b.name} (${b.id})` : b.id;
  const bits = [`SSM ${b.ssm}`, b.state];
  if (!b.sameVpc) bits.push("other VPC");
  return `${name} · ${bits.join(" · ")}`;
}

/** What the page starts with for each cluster: its saved or recommended choice. */
export function initialChoice(c: Cluster): Selection & { selected: boolean } {
  if (c.configured) return { id: c.id, access: c.access, bastion: c.bastion, selected: true };
  const access = c.recommended;
  const bastion = access === "ssm" ? c.bastions?.[0]?.id : undefined;
  return { id: c.id, access: access === "unreachable" ? undefined : access, bastion, selected: access !== "unreachable" };
}

/** Why a choice cannot be configured, or "" when it can. */
export function choiceProblem(c: Cluster, s: Selection): string {
  if (!s.access) return "Pick Direct or SSM tunnel";
  if (s.access === "ssm") {
    if (!s.bastion) return "Pick a bastion host";
    if (!/^(i|mi)-[0-9a-f]{8,17}$/.test(s.bastion)) return "Not an instance ID";
  }
  if (!c.endpoint) return "The cluster has no endpoint yet";
  return "";
}

/** Clusters grouped by account name, in order. */
export function byAccount(clusters: Cluster[]): [string, Cluster[]][] {
  const map = new Map<string, Cluster[]>();
  for (const c of clusters) {
    const key = `${c.accountName} (${c.accountId})`;
    map.set(key, [...(map.get(key) ?? []), c]);
  }
  return [...map.entries()];
}
