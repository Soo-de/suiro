import { http, HttpResponse, type RequestHandler } from "msw";

type Endpoint = { key: string; kind: string; namespace?: string };
type Item = {
  key: { source: string; destination: string; ports: { protocol: string; from: number; to: number } };
  verdict: string;
};

const once = ["endpoint", "source", "destination", "ports", "limit"];
const repeated = ["namespace", "sourceNamespace", "destinationNamespace", "verdict"];
const scope = ["namespace", "sourceNamespace", "destinationNamespace", "endpoint", "source", "destination"];
const verdicts = ["allow", "deny", "placement", "unknown"];
const portsPattern = /^(tcp|udp)\/(0|[1-9][0-9]{0,4})(-[1-9][0-9]{0,4})?$/;

/** Parses the `ports` parameter; undefined when it is not one the server accepts. */
function parsePorts(v: string): { protocol: string; from: number; to: number } | undefined {
  const m = portsPattern.exec(v);
  if (!m) return undefined;
  const from = Number(m[2]);
  const to = m[3] ? Number(m[3].slice(1)) : from;
  if (to > 65535 || (m[3] && from >= to)) return undefined;
  return { protocol: m[1]!, from, to };
}

/**
 * Answers `listPaths` of one analysis from its complete recorded list, by the server's rules. Returns the
 * items in canonical order, or undefined for a query the server would not answer in one 200 page.
 */
export function filterPaths(search: URLSearchParams, all: Item[], endpoints: Endpoint[]): Item[] | undefined {
  const known = new Map(endpoints.map((e) => [e.key, e]));
  for (const k of new Set(search.keys())) {
    if (!once.includes(k) && !repeated.includes(k)) return undefined;
  }
  for (const k of once) if (search.getAll(k).length > 1) return undefined;
  for (const [, v] of search) if (v === "") return undefined;
  if (!scope.some((k) => search.has(k))) return undefined;
  for (const k of ["endpoint", "source", "destination"]) {
    const v = search.get(k);
    if (v !== null && !known.has(v)) return undefined;
  }
  if (search.getAll("verdict").some((v) => !verdicts.includes(v))) return undefined;
  let limit = 200;
  const rawLimit = search.get("limit");
  if (rawLimit !== null) {
    if (!/^[1-9][0-9]*$/.test(rawLimit)) return undefined;
    limit = Number(rawLimit);
    if (limit > 1000) return undefined;
  }
  const rawPorts = search.get("ports");
  const ports = rawPorts === null ? undefined : parsePorts(rawPorts);
  if (rawPorts !== null && !ports) return undefined;

  // The namespace of an end counts only for a workload.
  const nsOf = (key: string) => {
    const e = known.get(key);
    return e?.kind === "workload" ? e.namespace : undefined;
  };
  const endIn = (key: string, param: string) => {
    const want = search.getAll(param);
    const ns = nsOf(key);
    return want.length === 0 || (ns !== undefined && want.includes(ns));
  };
  const endpoint = search.get("endpoint");
  const source = search.get("source");
  const destination = search.get("destination");
  const verdict = search.getAll("verdict");
  const nsEither = search.getAll("namespace");

  const items = all.filter(({ key, verdict: v }) => {
    const s = nsOf(key.source);
    const d = nsOf(key.destination);
    return (
      (nsEither.length === 0 || (s !== undefined && nsEither.includes(s)) || (d !== undefined && nsEither.includes(d))) &&
      endIn(key.source, "sourceNamespace") &&
      endIn(key.destination, "destinationNamespace") &&
      (endpoint === null || key.source === endpoint || key.destination === endpoint) &&
      (source === null || key.source === source) &&
      (destination === null || key.destination === destination) &&
      (!ports || (key.ports.protocol === ports.protocol && key.ports.from <= ports.to && ports.from <= key.ports.to)) &&
      (verdict.length === 0 || verdict.includes(v))
    );
  });
  return items.length > limit ? undefined : items;
}

/** A handler that answers the path lists of the given analyses by filtering their recorded complete lists. */
export function computedPathLists(lists: Record<string, { items: Item[]; endpoints: Endpoint[] }>): RequestHandler {
  return http.get("/api/v1/analyses/:id/paths", ({ request, params }) => {
    const src = lists[String(params.id)];
    if (!src) return undefined;
    const items = filterPaths(new URL(request.url).searchParams, src.items, src.endpoints);
    // Undefined falls through to the recorded fixtures, which refuse it like any unrecorded request.
    return items ? HttpResponse.json({ items }) : undefined;
  });
}
