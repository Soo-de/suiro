import { useSearchParams } from "react-router";
import { parseFilter, type Filter } from "./model";

/**
 * Filter and search kept in the URL (D13): a filter change is a history step, typing replaces the entry.
 * Only `filter` and `q` are written; every other parameter is kept as it is.
 */
export function useListUrlState() {
  const [params, setParams] = useSearchParams();
  const filter = parseFilter(params.get("filter"));
  const query = params.get("q") ?? "";

  function update(key: string, value: string | null, replace: boolean) {
    setParams(
      (p) => {
        const n = new URLSearchParams(p);
        if (value === null) n.delete(key);
        else n.set(key, value);
        return n;
      },
      { replace },
    );
  }

  return {
    filter,
    query,
    setFilter: (next: Filter) => update("filter", next === "all" ? null : next, false),
    setQuery: (next: string) => update("q", next === "" ? null : next, true),
  };
}
