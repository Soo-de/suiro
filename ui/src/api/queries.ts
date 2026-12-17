import { infiniteQueryOptions, queryOptions } from "@tanstack/react-query";
import { apiGet, type QueryValue } from "./client";
import type { AnalysisSummary, EnvironmentList, PathDetail, PathList, PathRef, ReasonList, SourceList } from "./types";

/**
 * The paths of one analysis under one query, page by page. An analysis never changes, so a page is fetched once;
 * a key change aborts the request nobody reads any more.
 */
export function pathsQuery(analysisId: number, query: Record<string, QueryValue>) {
  return infiniteQueryOptions({
    queryKey: ["paths", analysisId, query],
    queryFn: ({ signal, pageParam }) =>
      apiGet<PathList>(`/api/v1/analyses/${analysisId}/paths`, { ...query, cursor: pageParam }, { signal }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (page) => page.next,
    staleTime: Infinity,
    retryOnMount: false,
  });
}

/** The gate chain of one path; a key change aborts the request nobody reads any more. */
export function pathDetailQuery(analysisId: number, path: PathRef) {
  return queryOptions({
    queryKey: ["path", analysisId, path],
    queryFn: ({ signal }) =>
      apiGet<PathDetail>(
        `/api/v1/analyses/${analysisId}/paths/detail`,
        { source: path.source, destination: path.destination, ports: path.ports },
        { signal },
      ),
    staleTime: Infinity,
    retryOnMount: false,
  });
}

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
 * One analysis summary; analyses never change, so it is fetched at most once per id in a session. The answer,
 * a failure included, stays cached while nobody observes it, and a failure is not retried on mount: only an
 * explicit refetch (Refresh, Retry) asks again.
 */
export function analysisQuery(id: number) {
  return queryOptions({
    queryKey: analysisKey(id),
    queryFn: ({ signal }) => apiGet<AnalysisSummary>(`/api/v1/analyses/${id}`, undefined, { signal }),
    staleTime: Infinity,
    gcTime: Infinity,
    retryOnMount: false,
  });
}

/** The usual poll interval for sources; each caller sets its own `refetchInterval`. */
export const SOURCES_POLL_MS = 5000;

export const sourcesKey = (environment: string) => ["sources", environment] as const;

/** The registered sources of one environment. Does not poll by itself. */
export function sourcesQuery(environment: string) {
  return queryOptions({
    queryKey: sourcesKey(environment),
    queryFn: ({ signal }) =>
      apiGet<SourceList>(`/api/v1/environments/${encodeURIComponent(environment)}/sources`, undefined, { signal }),
  });
}

const levelsOf = (list: ReasonList) => new Map(list.items.map((r) => [r.code, r.level]));

/**
 * The level of every reason code. Fetched at most once in a session, a failure included: readers treat a
 * missing table as input level and show no error.
 */
export function reasonsQuery() {
  return queryOptions({
    queryKey: ["reasons"],
    queryFn: ({ signal }) => apiGet<ReasonList>("/api/v1/reasons", undefined, { signal }),
    select: levelsOf,
    staleTime: Infinity,
    gcTime: Infinity,
    retryOnMount: false,
    refetchOnReconnect: false,
  });
}
