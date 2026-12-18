import { useInfiniteQuery } from "@tanstack/react-query";
import { useEffect } from "react";
import { pathsQuery } from "../../../api/queries";
import type { Path } from "../../../api/types";
import type { PathsRequest } from "../../../lib/path-filter";
import { useLoadError } from "../../../lib/use-load-error";

/** More paths than this are not loaded for the map. */
export const MAX_MAP_PATHS = 5000;

/** The query of the list without its verdicts, which the map applies itself, in the largest pages. */
export function mapQuery(query: PathsRequest["query"]): PathsRequest["query"] {
  const rest = { ...query };
  delete rest["verdict"];
  return { ...rest, limit: 1000 };
}

/**
 * Every path of the request, loaded page by page. `paths` is set only when the set is complete, `tooMany` when
 * loading stopped at the limit with more to come; after an error nothing is asked for until `retry`.
 */
export function useMapPaths(
  analysisId: number,
  request: PathsRequest | undefined,
  enabled: boolean,
): { paths?: Path[]; loaded: number; tooMany: boolean; error: unknown; retry(): void } {
  const result = useInfiniteQuery({ ...pathsQuery(analysisId, mapQuery(request?.query ?? {})), enabled });
  const items = result.data?.pages.flatMap((p) => p.items) ?? [];
  const loaded = items.length;
  const tooMany = result.hasNextPage && loaded >= MAX_MAP_PATHS;
  const firstError = useLoadError(result);

  const next = enabled && result.hasNextPage && !tooMany && !result.isError && !result.isFetching;
  const { fetchNextPage, data } = result;
  const pages = data?.pages.length;
  useEffect(() => {
    if (next) void fetchNextPage({ cancelRefetch: false });
  }, [next, pages, fetchNextPage]);

  const complete = result.data !== undefined && !result.hasNextPage && !result.isError;
  return {
    ...(complete && { paths: items }),
    loaded,
    tooMany,
    error: result.data ? (result.error ?? undefined) : firstError,
    retry() {
      if (result.data) void result.fetchNextPage({ cancelRefetch: false });
      else void result.refetch({ cancelRefetch: false });
    },
  };
}
