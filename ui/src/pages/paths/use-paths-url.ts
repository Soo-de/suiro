import { useLocation, type To } from "react-router";
import type { PathRef } from "../../api/types";
import { openPairChanges, openPathChanges, readOpenPath, readPair, type Pair } from "../../lib/open-path";
import {
  ENDPOINT_KEYS,
  filterChanges,
  hasScope,
  NAMESPACE_KEYS,
  PATH_FILTER_KEYS,
  readPathFilter,
  type PathFilter,
} from "../../lib/path-filter";
import { mergeParams, useUrlParams, type ParamChanges } from "../../lib/use-url-params";

const NO_SCOPE: ParamChanges = Object.fromEntries([...NAMESPACE_KEYS, ...ENDPOINT_KEYS].map((key) => [key, null]));
const NO_FILTERS: ParamChanges = Object.fromEntries(PATH_FILTER_KEYS.map((key) => [key, null]));

/** The filters and the open path held by the address, and writers for them; every write is a history step. */
export function usePathsUrl() {
  const [params, write] = useUrlParams();
  const { pathname } = useLocation();
  const { filter, ignored: ignoredFilters } = readPathFilter(params);
  const { path, ignored: ignoredPath } = readOpenPath(params);

  function target(changes: ParamChanges): To {
    const search = mergeParams(params, changes).toString();
    return { pathname, search: search === "" ? "" : `?${search}` };
  }

  return {
    filter,
    ignored: [...ignoredFilters, ...ignoredPath],
    hasFilterKeys: PATH_FILTER_KEYS.some((key) => params.has(key)),
    scopeSet: hasScope(filter),
    path,
    pair: readPair(params),
    info: params.get("panel") === "info",
    /** Whether the address asks for the Map view. */
    map: params.get("view") === "map",
    set(changes: Partial<PathFilter>) {
      write(filterChanges(changes), false);
    },
    to: (changes: Partial<PathFilter>): To => target(filterChanges(changes)),
    clear() {
      write(NO_FILTERS, false);
    },
    pathTo: (ref: PathRef): To => target(openPathChanges(ref)),
    infoTo: (on: boolean): To => target({ panel: on ? "info" : null }),
    pairTo: (pair: Pair): To => target(openPairChanges(pair)),
    /** The other view; an open pair belongs to the map and closes with it. */
    viewTo: (map: boolean): To =>
      target(map ? { view: "map" } : { view: null, "pair.source": null, "pair.destination": null }),
    /** The same view with `changes` as its whole scope; ports and verdicts stay, an open panel closes. */
    scopeTo: (changes: Partial<PathFilter>): To =>
      target({ ...NO_SCOPE, ...filterChanges(changes), ...openPathChanges(undefined) }),
    listTo: (changes: Partial<PathFilter>): To =>
      target({ ...NO_FILTERS, ...filterChanges(changes), ...openPathChanges(undefined), view: null }),
    close() {
      write(openPathChanges(undefined), false);
    },
  };
}
