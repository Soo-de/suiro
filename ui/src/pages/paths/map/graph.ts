import type { AnalysisSummary, Edge, EdgeGroup, Endpoint, Path, Verdict } from "../../../api/types";
import { endpointIndex, endpointName, endpointQualifier } from "../../../lib/endpoints";
import { pairText, type Pair } from "../../../lib/open-path";
import { formatCount, totalOf, type Counts } from "../../../lib/status";
import { VERDICTS } from "../../../lib/verdict";

export type Reach = "open" | "partly" | "unknown" | "blocked";
export type MapNode = {
  id: string;
  group: EdgeGroup;
  name: string;
  detail?: string;
  /** The namespace whose box holds the node. */
  box?: string;
  network: boolean;
};
export type MapArrow = { id: string; source: string; destination: string; counts: Counts; reach: Reach };
export type MapGraph = { nodes: MapNode[]; arrows: MapArrow[] };
/** Arrows of one side of a node that are said in words: `count` of the node's `total` on that side. */
export type Note = { reach: Reach; side: "in" | "out"; count: number; total: number };
export type Drawing = {
  nodes: (MapNode & { notes: Note[] })[];
  arrows: (MapArrow & { atRest: boolean })[];
  unconnected: string[];
  filteredOut: number;
};

export const REACHES: readonly Reach[] = ["open", "partly", "unknown", "blocked"];
export const REACH_VERDICT: Record<Reach, Verdict> = {
  open: "allow",
  partly: "placement",
  unknown: "unknown",
  blocked: "deny",
};
export const REACH_LABEL: Record<Reach, string> = {
  open: "Open",
  partly: "Partly open",
  unknown: "Unknown",
  blocked: "Blocked",
};

/** More arrows of one kind on one side of a node than this are said in words. */
const MAX_DRAWN = 5;
const NETWORK_KINDS = ["internet", "external-private", "link-local"];

export function reachOf(counts: Counts): Reach {
  if (counts.allow > 0 && counts.allow === totalOf(counts)) return "open";
  if (counts.allow > 0 || counts.placement > 0) return "partly";
  return counts.unknown > 0 ? "unknown" : "blocked";
}

const byId = <T extends { id: string }>(a: T, b: T) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0);

const arrow = (id: string, source: string, destination: string, counts: Counts): MapArrow => ({
  id,
  source,
  destination,
  counts,
  reach: reachOf(counts),
});

function endpointNode(id: string, key: string, endpoint: Endpoint | undefined): MapNode {
  const detail = endpoint ? endpointQualifier(endpoint) : "hidden endpoint";
  return {
    id,
    group: { endpoint: key },
    name: endpointName(key, endpoint),
    ...(detail !== undefined && { detail }),
    network: endpoint !== undefined && NETWORK_KINDS.includes(endpoint.kind),
  };
}

/** One node per namespace and other endpoint of the edges, one arrow per edge; both sorted by id. */
export function namespaceGraph(summary: AnalysisSummary): MapGraph {
  const endpoints = endpointIndex(summary);
  const nodes = new Map<string, MapNode>();

  const nodeOf = (group: Edge["source"]): string => {
    const namespace = group.namespace;
    const id = namespace !== undefined ? `ns:${namespace}` : `ep:${group.endpoint ?? ""}`;
    if (nodes.has(id)) return id;
    if (namespace === undefined) {
      const key = group.endpoint ?? "";
      nodes.set(id, endpointNode(id, key, endpoints.get(key)));
    } else {
      const count = summary.endpoints.filter((e) => e.kind === "workload" && e.namespace === namespace).length;
      const detail = `${formatCount(count)} ${count === 1 ? "workload" : "workloads"}`;
      nodes.set(id, { id, group: { namespace }, name: namespace, detail, network: false });
    }
    return id;
  };

  const arrows = summary.edges
    .filter((e) => totalOf(e.verdicts) > 0)
    .map((e) => {
      const source = nodeOf(e.source);
      const destination = nodeOf(e.destination);
      return arrow(`${source} → ${destination}`, source, destination, { ...e.verdicts });
    });
  return { nodes: [...nodes.values()].sort(byId), arrows: arrows.sort(byId) };
}

/** One node per endpoint of the paths, one arrow per pair; both sorted by id. */
export function workloadGraph(paths: readonly Path[], endpoints: ReadonlyMap<string, Endpoint>): MapGraph {
  const nodes = new Map<string, MapNode>();
  const pairs = new Map<string, { pair: Pair; counts: Counts }>();

  const addNode = (key: string) => {
    if (nodes.has(key)) return;
    const endpoint = endpoints.get(key);
    if (endpoint?.kind === "workload" && endpoint.namespace !== undefined) {
      nodes.set(key, {
        id: key,
        group: { endpoint: key },
        name: endpoint.name,
        box: endpoint.namespace,
        network: false,
      });
    } else {
      nodes.set(key, endpointNode(key, key, endpoint));
    }
  };

  for (const { key, verdict } of paths) {
    addNode(key.source);
    addNode(key.destination);
    const pair = { source: key.source, destination: key.destination };
    const id = pairText(pair);
    let entry = pairs.get(id);
    if (!entry) {
      entry = { pair, counts: { allow: 0, deny: 0, placement: 0, unknown: 0 } };
      pairs.set(id, entry);
    }
    entry.counts[verdict] += 1;
  }

  const arrows = [...pairs].map(([id, { pair, counts }]) => arrow(id, pair.source, pair.destination, counts));
  return { nodes: [...nodes.values()].sort(byId), arrows: arrows.sort(byId) };
}

/**
 * What the chosen verdicts leave of the graph: arrows with such a path, and nodes with such an arrow. An arrow
 * with `atRest` false is one a note on a node speaks for.
 */
export function draw(graph: MapGraph, verdicts: readonly Verdict[], keep?: string): Drawing {
  const shown = graph.arrows.filter((a) => VERDICTS.some((v) => verdicts.includes(v) && a.counts[v] > 0));
  // The open pair is drawn whatever the verdicts say; it takes no part in the notes, so they count as before.
  const kept =
    keep === undefined || shown.some((a) => a.id === keep) ? undefined : graph.arrows.find((a) => a.id === keep);
  const keptEnds = new Set(kept ? [kept.source, kept.destination] : []);
  const noted = new Set<string>();
  const unconnected: string[] = [];
  const nodes: Drawing["nodes"] = [];

  const sides = [
    { side: "in" as const, end: "destination" as const, reaches: REACHES },
    // Who reaches a node is never left to the far end alone, so only what is closed is noted outwards.
    { side: "out" as const, end: "source" as const, reaches: ["unknown", "blocked"] as const },
  ];
  // Indexed once per side, so the work stays linear in the arrows.
  const index = (list: readonly MapArrow[], end: "source" | "destination") => {
    const map = new Map<string, MapArrow[]>();
    for (const a of list) {
      const at = map.get(a[end]);
      if (at) at.push(a);
      else map.set(a[end], [a]);
    }
    return map;
  };
  const indexed = sides.map((s) => ({ ...s, all: index(graph.arrows, s.end), shown: index(shown, s.end) }));

  for (const node of graph.nodes) {
    const notes: Note[] = [];
    let connected = false;
    for (const { side, reaches, all, shown: visible } of indexed) {
      const total = all.get(node.id)?.length ?? 0;
      const here = visible.get(node.id) ?? [];
      if (here.length > 0 || keptEnds.has(node.id)) connected = true;
      for (const reach of reaches) {
        const group = here.filter((a) => a.reach === reach);
        const count = group.length;
        if (count > MAX_DRAWN || (count === total && total > 1)) {
          notes.push({ reach, side, count, total });
          for (const a of group) noted.add(a.id);
        }
      }
    }
    if (connected) nodes.push({ ...node, notes });
    else unconnected.push(node.name);
  }

  return {
    nodes,
    arrows: [...shown.map((a) => ({ ...a, atRest: !noted.has(a.id) })), ...(kept ? [{ ...kept, atRest: true }] : [])],
    unconnected,
    filteredOut: graph.arrows.length - shown.length - (kept ? 1 : 0),
  };
}

const PREFIX: Record<Note["side"], Partial<Record<Reach, string>>> = {
  in: { open: "Open to", partly: "Partly open to", unknown: "Unknown from", blocked: "Blocked from" },
  out: { unknown: "Unknown to", blocked: "Blocked to" },
};

/** The note in words; `scoped` when only the paths in view were asked for. */
export function noteText(note: Note, scoped: boolean): string {
  const end = note.side === "in" ? "source" : "destination";
  const what =
    note.count === note.total
      ? `every ${end}`
      : `${formatCount(note.count)} of ${formatCount(note.total)} ${end}s`;
  return `${PREFIX[note.side][note.reach] ?? ""} ${what}${scoped ? " shown" : ""}`;
}
