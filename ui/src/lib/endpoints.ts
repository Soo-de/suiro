import type { AnalysisSummary, Endpoint } from "../api/types";

export function endpointIndex(summary: AnalysisSummary): Map<string, Endpoint> {
  return new Map(summary.endpoints.map((e) => [e.key, e]));
}

/**
 * The namespaces of the edges' groups, sorted by name, so hidden endpoints do not lose one. `workloads` counts
 * only the listed workload endpoints.
 */
export function workloadNamespaces(summary: AnalysisSummary): { name: string; workloads: number }[] {
  const names = new Set<string>();
  for (const e of summary.edges) {
    for (const group of [e.source, e.destination]) if (group.namespace) names.add(group.namespace);
  }
  return [...names].sort().map((name) => ({
    name,
    workloads: summary.endpoints.filter((e) => e.kind === "workload" && e.namespace === name).length,
  }));
}

export const endpointName = (key: string, ep?: Endpoint): string => ep?.name ?? key;
