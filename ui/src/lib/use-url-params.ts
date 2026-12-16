import { useSearchParams } from "react-router";

/** New values by key: a list repeats the key; `null` or an empty list removes it. */
export type ParamChanges = Record<string, string | readonly string[] | null>;

/** A copy of `params` with `changes` applied; keys not named are kept as they are. */
export function mergeParams(params: URLSearchParams, changes: ParamChanges): URLSearchParams {
  const merged = new URLSearchParams(params);
  for (const [key, value] of Object.entries(changes)) {
    if (typeof value === "string") {
      merged.set(key, value);
      continue;
    }
    merged.delete(key);
    for (const one of value ?? []) merged.append(key, one);
  }
  return merged;
}

/**
 * The address's parameters and a writer for some of them: keys not named are kept as they are, and the write is
 * a history step unless `replace` is set.
 */
export function useUrlParams(): [URLSearchParams, (changes: ParamChanges, replace: boolean) => void] {
  const [params, setParams] = useSearchParams();

  function write(changes: ParamChanges, replace: boolean) {
    setParams((p) => mergeParams(p, changes), { replace });
  }

  return [params, write];
}
