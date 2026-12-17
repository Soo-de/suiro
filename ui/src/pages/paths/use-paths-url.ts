import { useLocation, type To } from "react-router";
import type { PathRef } from "../../api/types";
import { openPathChanges, readOpenPath } from "../../lib/open-path";
import { filterChanges, hasScope, PATH_FILTER_KEYS, readPathFilter, type PathFilter } from "../../lib/path-filter";
import { mergeParams, useUrlParams, type ParamChanges } from "../../lib/use-url-params";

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
    info: params.get("panel") === "info",
    set(changes: Partial<PathFilter>) {
      write(filterChanges(changes), false);
    },
    to: (changes: Partial<PathFilter>): To => target(filterChanges(changes)),
    clear() {
      write(NO_FILTERS, false);
    },
    pathTo: (ref: PathRef): To => target(openPathChanges(ref)),
    infoTo: (on: boolean): To => target({ panel: on ? "info" : null }),
    listTo: (changes: Partial<PathFilter>): To =>
      target({ ...NO_FILTERS, ...filterChanges(changes), ...openPathChanges(undefined) }),
    close() {
      write(openPathChanges(undefined), false);
    },
  };
}
