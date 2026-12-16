import { useSearchParams } from "react-router";

/** New values by key: a list repeats the key; `null` or an empty list removes it. */
export type ParamChanges = Record<string, string | readonly string[] | null>;

/**
 * The address's parameters and a writer for some of them: keys not named are kept as they are, and the write is
 * a history step unless `replace` is set.
 */
export function useUrlParams(): [URLSearchParams, (changes: ParamChanges, replace: boolean) => void] {
  const [params, setParams] = useSearchParams();

  function write(changes: ParamChanges, replace: boolean) {
    setParams(
      (p) => {
        const n = new URLSearchParams(p);
        for (const [key, value] of Object.entries(changes)) {
          if (typeof value === "string") {
            n.set(key, value);
            continue;
          }
          n.delete(key);
          for (const one of value ?? []) n.append(key, one);
        }
        return n;
      },
      { replace },
    );
  }

  return [params, write];
}
