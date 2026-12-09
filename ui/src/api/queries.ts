import { queryOptions } from "@tanstack/react-query";
import { apiGet } from "./client";
import type { AnalysisSummary, EnvironmentList } from "./types";

export const ENVIRONMENTS_POLL_MS = 5000;

/** The environment list, polled every 5 s while the tab is visible. */
export function environmentsQuery() {
  return queryOptions({
    queryKey: ["environments"],
    queryFn: ({ signal }) => apiGet<EnvironmentList>("/api/v1/environments", undefined, { signal }),
    refetchInterval: ENVIRONMENTS_POLL_MS,
  });
}

/** The cache key of one analysis summary, for reading or refetching it outside a query hook. */
export const analysisKey = (id: number) => ["analysis", id] as const;

/**
 * One analysis summary; analyses never change, so it is fetched once per id. A failed fetch is not retried
 * on mount: only an explicit refetch (Refresh, Retry) asks again.
 */
export function analysisQuery(id: number) {
  return queryOptions({
    queryKey: analysisKey(id),
    queryFn: ({ signal }) => apiGet<AnalysisSummary>(`/api/v1/analyses/${id}`, undefined, { signal }),
    staleTime: Infinity,
    retryOnMount: false,
  });
}
