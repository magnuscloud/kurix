import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import { objectPath } from "../lib/api";

// Kinds that live outside any namespace.
const CLUSTER_SCOPED = new Set([
  "node",
  "namespace",
  "persistentvolume",
  "storageclass",
  "clusterrole",
  "clusterrolebinding",
  "customresourcedefinition",
  "ingressclass",
]);

/** The explorer type of a kind ("Pod" -> "pod"; the engine resolves kinds). */
export function typeOf(kind: string): string {
  return kind.toLowerCase();
}

/**
 * Link to an object's page in the Explorer, with its Describe, YAML and
 * (for pods) Logs tabs. Safe inside clickable table rows.
 */
export function ResourceLink({
  kind,
  namespace,
  name,
  tab,
  children,
}: {
  kind: string;
  namespace?: string;
  name: string;
  tab?: "describe" | "yaml" | "logs";
  children?: ReactNode;
}) {
  const ns = CLUSTER_SCOPED.has(typeOf(kind)) ? undefined : namespace;
  return (
    <Link to={objectPath(typeOf(kind), ns, name, tab)} onClick={(e) => e.stopPropagation()} title={`Open ${kind} ${name} in the Explorer`}>
      {children ?? name}
    </Link>
  );
}

/** "Kind/name" (as in events) as a link; plain text when it cannot be parsed. */
export function ObjectRefLink({ object, namespace }: { object: string; namespace?: string }) {
  const i = object.indexOf("/");
  if (i < 0) return <>{object}</>;
  return (
    <ResourceLink kind={object.slice(0, i)} namespace={namespace} name={object.slice(i + 1)}>
      {object}
    </ResourceLink>
  );
}
