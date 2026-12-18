import type { AnalysisSummary, Verdict } from "../api/types";
import { workloadNamespaces } from "./endpoints";
import { isOpenPathKey } from "./open-path";
import { isPortsParam } from "./ports";
import { mergeParams, type ParamChanges } from "./use-url-params";
import { isVerdict, VERDICTS } from "./verdict";

/** The Paths filters, under the parameter names of `listPaths`; the address uses the same ones. */
export type PathFilter = {
  namespace: string[];
  sourceNamespace: string[];
  destinationNamespace: string[];
  endpoint?: string | undefined;
  source?: string | undefined;
  destination?: string | undefined;
  ports?: string | undefined;
  verdict: Verdict[];
};

export const NAMESPACE_KEYS = ["namespace", "sourceNamespace", "destinationNamespace"] as const;
export const ENDPOINT_KEYS = ["endpoint", "source", "destination"] as const;
export const PATH_FILTER_KEYS: readonly (keyof PathFilter)[] = [...NAMESPACE_KEYS, ...ENDPOINT_KEYS, "ports", "verdict"];

const isFilterKey = (key: string): key is keyof PathFilter => (PATH_FILTER_KEYS as readonly string[]).includes(key);

/** The valid filters of an address, and each dropped `key=value` in address order. */
export function readPathFilter(params: URLSearchParams): { filter: PathFilter; ignored: string[] } {
  const filter: PathFilter = { namespace: [], sourceNamespace: [], destinationNamespace: [], verdict: [] };
  const ignored: string[] = [];
  // A single-valued key is settled by its first non-empty value, valid or not.
  const taken = new Set<string>();
  for (const [key, value] of params) {
    if (!isFilterKey(key)) continue;
    const drop = () => ignored.push(`${key}=${value}`);
    if (key === "verdict") {
      if (!isVerdict(value)) drop();
      else if (!filter.verdict.includes(value)) filter.verdict.push(value);
    } else if (key === "namespace" || key === "sourceNamespace" || key === "destinationNamespace") {
      if (value === "") drop();
      else if (!filter[key].includes(value)) filter[key].push(value);
    } else if (value === "" || taken.has(key)) {
      drop();
    } else {
      taken.add(key);
      if (key === "ports" && !isPortsParam(value)) drop();
      else filter[key] = value;
    }
  }
  return { filter, ignored };
}

export function ignoredNote(ignored: readonly string[]): string {
  const what = ignored.length === 1 ? "an invalid filter" : "invalid filters";
  return `Ignored ${what} from the address: ${ignored.join(", ")}`;
}

/** Whether a filter that narrows which paths are asked for is set; `ports` and `verdict` are not such. */
export const hasScope = (f: PathFilter): boolean =>
  NAMESPACE_KEYS.some((k) => f[k].length > 0) || ENDPOINT_KEYS.some((k) => f[k] !== undefined);

export type MissingNamespace = { key: (typeof NAMESPACE_KEYS)[number]; value: string };

export type PathsRequest = {
  query: Record<string, string | number | string[]>;
  /** The filter as asked, without the namespaces the analysis does not have. */
  scoped: PathFilter;
  missingNamespaces: MissingNamespace[];
};

/**
 * The `listPaths` query of a filter on one analysis. The API wants a scope, so without one every workload
 * namespace is asked for; undefined when there is none to ask for.
 */
export function pathsRequest(filter: PathFilter, summary: AnalysisSummary): PathsRequest | undefined {
  const names = workloadNamespaces(summary).map((n) => n.name);
  const scoped: PathFilter = { ...filter };
  const missingNamespaces: MissingNamespace[] = [];
  for (const key of NAMESPACE_KEYS) {
    scoped[key] = filter[key].filter((value) => {
      const known = names.includes(value);
      if (!known) missingNamespaces.push({ key, value });
      return known;
    });
  }

  const query: PathsRequest["query"] = {};
  for (const key of NAMESPACE_KEYS) if (scoped[key].length > 0) query[key] = [...scoped[key]].sort();
  for (const key of [...ENDPOINT_KEYS, "ports"] as const) {
    const value = scoped[key];
    if (value !== undefined) query[key] = value;
  }
  if (!hasScope(scoped)) {
    if (names.length === 0) return undefined;
    query["namespace"] = names;
  }
  if (scoped.verdict.length > 0) query["verdict"] = VERDICTS.filter((v) => scoped.verdict.includes(v));
  query["limit"] = 200;
  return { query, scoped, missingNamespaces };
}

export function filterChanges(changes: Partial<PathFilter>): ParamChanges {
  return Object.fromEntries(Object.entries(changes).map(([key, value]) => [key, value ?? null]));
}

/** `params` with the keys present in `changes` written; `undefined` or an empty list removes one. */
export function withFilter(params: URLSearchParams, changes: Partial<PathFilter>): URLSearchParams {
  return mergeParams(params, filterChanges(changes));
}

/** The filter, view and open-path parameters of a query string as they are, "" when it has none. */
export function keepPathFilters(search: string): string {
  const kept = new URLSearchParams(
    [...new URLSearchParams(search)].filter(([key]) => isFilterKey(key) || isOpenPathKey(key) || key === "view"),
  ).toString();
  return kept === "" ? "" : `?${kept}`;
}
