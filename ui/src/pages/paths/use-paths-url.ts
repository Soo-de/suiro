import { useLocation, type To } from "react-router";
import { filterChanges, hasScope, PATH_FILTER_KEYS, readPathFilter, withFilter, type PathFilter } from "../../lib/path-filter";
import { useUrlParams } from "../../lib/use-url-params";

/** The filters held by the address, and writers for them; every write is a history step. */
export function usePathsUrl() {
  const [params, write] = useUrlParams();
  const { pathname } = useLocation();
  const { filter, ignored } = readPathFilter(params);

  return {
    filter,
    ignored,
    hasFilterKeys: PATH_FILTER_KEYS.some((key) => params.has(key)),
    scopeSet: hasScope(filter),
    set(changes: Partial<PathFilter>) {
      write(filterChanges(changes), false);
    },
    to(changes: Partial<PathFilter>): To {
      const search = withFilter(params, changes).toString();
      return { pathname, search: search === "" ? "" : `?${search}` };
    },
    clear() {
      write(Object.fromEntries(PATH_FILTER_KEYS.map((key) => [key, null])), false);
    },
  };
}
