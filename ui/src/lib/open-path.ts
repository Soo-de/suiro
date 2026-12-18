import type { PathKey, PathRef } from "../api/types";
import { formatPorts, isPortsParam } from "./ports";
import type { ParamChanges } from "./use-url-params";

const PATH_KEYS = ["path.source", "path.destination", "path.ports"];
const PAIR_KEYS = ["pair.source", "pair.destination"];
const OPEN_PATH_KEYS = [...PATH_KEYS, ...PAIR_KEYS, "panel"];

/** Whether an address key belongs to the open path or pair, or to the panel's tab. */
export const isOpenPathKey = (key: string): boolean => OPEN_PATH_KEYS.includes(key);

export const pathRef = (key: PathKey): PathRef => ({
  source: key.source,
  destination: key.destination,
  ports: formatPorts(key.ports),
});

export const pathRefText = (ref: PathRef): string => `${ref.source} → ${ref.destination} : ${ref.ports}`;

/** A source and destination pair, whatever their ports. */
export type Pair = { source: string; destination: string };

/** A pair as text; it is how the text of each of its paths begins. */
export const pairText = (pair: Pair): string => `${pair.source} → ${pair.destination}`;

/** The open path of an address; when it is not valid, undefined and each `path.*` entry as `key=value`. */
export function readOpenPath(params: URLSearchParams): { path?: PathRef; ignored: string[] } {
  const entries = [...params].filter(([key]) => PATH_KEYS.includes(key));
  if (entries.length === 0) return { ignored: [] };
  const [source, destination, ports] = PATH_KEYS.map((key) => params.getAll(key));
  const one = (v: string[] | undefined) => (v?.length === 1 && v[0] !== "" ? v[0] : undefined);
  const s = one(source);
  const d = one(destination);
  const p = one(ports);
  if (s !== undefined && d !== undefined && p !== undefined && isPortsParam(p)) {
    return { path: { source: s, destination: d, ports: p }, ignored: [] };
  }
  return { ignored: entries.map(([key, value]) => `${key}=${value}`) };
}

/** The open pair of an address; undefined when either end is missing or not single. */
export function readPair(params: URLSearchParams): Pair | undefined {
  const [source, destination] = PAIR_KEYS.map((key) => {
    const values = params.getAll(key);
    return values.length === 1 ? values[0] : undefined;
  });
  return source && destination ? { source, destination } : undefined;
}

/** The address changes that open `pair`, in place of an open path; undefined closes it. */
export function openPairChanges(pair: Pair | undefined): ParamChanges {
  return {
    ...openPathChanges(undefined),
    "pair.source": pair?.source ?? null,
    "pair.destination": pair?.destination ?? null,
  };
}

/** The address changes that open `path` on Details, or close the panel when it is undefined; a pair closes. */
export function openPathChanges(path: PathRef | undefined): ParamChanges {
  return {
    "pair.source": null,
    "pair.destination": null,
    "path.source": path?.source ?? null,
    "path.destination": path?.destination ?? null,
    "path.ports": path?.ports ?? null,
    panel: null,
  };
}

/** The key of a path named by a valid `ports` parameter, as the list and the answer sentences use it. */
export function keyOf(ref: PathRef): PathKey {
  const [protocol = "", range = ""] = ref.ports.split("/");
  const [from = "0", to = from] = range.split("-");
  return { source: ref.source, destination: ref.destination, ports: { protocol, from: Number(from), to: Number(to) } };
}
