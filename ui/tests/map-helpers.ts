import type { AnalysisSummary, Endpoint, Path } from "../src/api/types";
import { draw, noteText, type MapGraph } from "../src/pages/paths/map/graph";
import { fixture, type Doc } from "./environments-helpers";

export type Drawing = ReturnType<typeof draw>;
export type MapVerdict = "allow" | "placement" | "unknown" | "deny";

export const testMapDefault: MapVerdict[] = ["allow", "placement", "unknown"];
export const testMapAll: MapVerdict[] = ["allow", "placement", "unknown", "deny"];

export const testMapSummary = (id: number): AnalysisSummary => fixture(`analysis-${id}`) as AnalysisSummary;
export const testMapEndpoints = (s: AnalysisSummary): Map<string, Endpoint> => new Map(s.endpoints.map((e) => [e.key, e]));

export const testMapCounts = (c: Partial<Record<MapVerdict, number>> = {}) => ({
  allow: 0,
  deny: 0,
  placement: 0,
  unknown: 0,
  ...c,
});

export type MapSpec = [string, string, Partial<Record<MapVerdict, number>>];

/** A graph built by hand: arrows as [source, destination, verdict counts]. */
export function testMapGraph(arrows: MapSpec[]): MapGraph {
  const ids = [...new Set(arrows.flatMap(([s, d]) => [s, d]))];
  return {
    nodes: ids.map((id) => ({ id, group: { endpoint: id }, name: id, network: false })),
    arrows: arrows.map(([source, destination, c]) => {
      const counts = testMapCounts(c);
      const reach =
        counts.allow && !counts.deny && !counts.placement && !counts.unknown
          ? "open"
          : counts.allow || counts.placement
            ? "partly"
            : counts.unknown
              ? "unknown"
              : "blocked";
      return { id: `${source} → ${destination}`, source, destination, counts, reach };
    }),
  };
}

export const testMapNode = (d: Drawing, id: string): Doc => {
  const n = d.nodes.find((x) => x.id === id);
  if (!n) throw new Error(`no node ${id} in ${d.nodes.map((x) => x.id).join(", ")}`);
  return n;
};

/** The note texts of one node, sorted. */
export const testMapNotes = (d: Drawing, id: string, scoped = false): string[] =>
  (testMapNode(d, id).notes as Drawing["nodes"][number]["notes"]).map((n) => noteText(n, scoped)).sort();

export const testMapAtRest = (d: Drawing): string[] => d.arrows.filter((a) => a.atRest).map((a) => a.id).sort();

export const testMapPath = (source: string, destination: string, verdict: MapVerdict, from = 0): Path => ({
  key: { source, destination, ports: { protocol: "tcp", from, to: from } },
  verdict,
});

/** The 280 recorded paths of analysis 24's default namespace. */
export const testMapPaths24 = (): Path[] => [
  ...(fixture("paths-24-page-1").items as Path[]),
  ...(fixture("paths-24-page-2").items as Path[]),
];
