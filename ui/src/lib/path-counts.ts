import type { Edge, Endpoint, Verdict } from "../api/types";
import type { PathFilter } from "./path-filter";
import { formatCount, totalOf, type Counts } from "./status";
import { VERDICTS } from "./verdict";

/**
 * The paths per verdict that `scoped` asks for, ignoring its verdicts, summed from the summary's edges; undefined
 * when edges cannot tell: a port filter, or an end that is a workload or not listed.
 */
export function exactCounts(
  edges: readonly Edge[],
  endpoints: ReadonlyMap<string, Endpoint>,
  scoped: PathFilter,
): Counts | undefined {
  const { namespace, sourceNamespace, destinationNamespace, endpoint, source, destination, ports } = scoped;
  if (ports !== undefined) return undefined;
  for (const key of [endpoint, source, destination]) {
    if (key === undefined) continue;
    const kind = endpoints.get(key)?.kind;
    if (kind === undefined || kind === "workload") return undefined;
  }

  const has = (names: readonly string[], name: string | undefined) => name !== undefined && names.includes(name);
  const matches = ({ source: from, destination: to }: Edge) =>
    (namespace.length === 0 || has(namespace, from.namespace) || has(namespace, to.namespace)) &&
    (sourceNamespace.length === 0 || has(sourceNamespace, from.namespace)) &&
    (destinationNamespace.length === 0 || has(destinationNamespace, to.namespace)) &&
    (endpoint === undefined || from.endpoint === endpoint || to.endpoint === endpoint) &&
    (source === undefined || from.endpoint === source) &&
    (destination === undefined || to.endpoint === destination);

  const counts: Counts = { allow: 0, deny: 0, placement: 0, unknown: 0 };
  for (const edge of edges.filter(matches)) {
    for (const v of VERDICTS) counts[v] += edge.verdicts[v];
  }
  return counts;
}

const paths = (n: number) => `${formatCount(n)} ${n === 1 ? "path" : "paths"}`;

/** The paths of `exact` that the verdict filter keeps. */
const selected = (exact: Counts, verdicts: readonly Verdict[]) =>
  verdicts.length === 0 ? totalOf(exact) : verdicts.reduce((n, v) => n + exact[v], 0);

/** The count above the table; `loaded` and `more` matter only without an exact count. */
export function countLine(exact: Counts | undefined, verdicts: readonly Verdict[], loaded: number, more: boolean): string {
  if (!exact) return more ? `${paths(loaded)} loaded · more available` : paths(loaded);
  if (verdicts.length === 0) return paths(totalOf(exact));
  return `${formatCount(selected(exact, verdicts))} of ${paths(totalOf(exact))}`;
}

/** What is on screen while further pages exist. */
export function footerLine(exact: Counts | undefined, verdicts: readonly Verdict[], loaded: number): string {
  if (!exact) return `${paths(loaded)} loaded`;
  return `Showing ${formatCount(loaded)} of ${formatCount(selected(exact, verdicts))}`;
}
