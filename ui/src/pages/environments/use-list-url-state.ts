import { useUrlParams } from "../../lib/use-url-params";
import { parseFilter, type Filter } from "./model";

/**
 * Filter and search kept in the URL (D13): a filter change is a history step, typing replaces the entry.
 * Only `filter` and `q` are written; every other parameter is kept as it is.
 */
export function useListUrlState() {
  const [params, write] = useUrlParams();
  const filter = parseFilter(params.get("filter"));
  const query = params.get("q") ?? "";

  return {
    filter,
    query,
    setFilter: (next: Filter) => write({ filter: next === "all" ? null : next }, false),
    setQuery: (next: string) => write({ q: next === "" ? null : next }, true),
  };
}
