import { useQueries, useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { isApiError, type ApiError } from "../api/errors";
import { analysisQuery, environmentsQuery, reasonsQuery, SOURCES_POLL_MS, sourcesQuery } from "../api/queries";
import { progressOf, type FollowedApplication, type Progress } from "./progress-model";

const CLOCK_TICK_MS = 30_000;

/** The current time, refreshed every 30 s; never older than `atLeast`. */
function useClock(atLeast = 0): Date {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const id = setInterval(() => setNow(new Date()), CLOCK_TICK_MS);
    return () => clearInterval(id);
  }, []);
  return atLeast > now.getTime() ? new Date(atLeast) : now;
}

type Answer = { error: unknown; errorUpdatedAt: number; dataUpdatedAt: number };

/** The error of a query whose latest answer was a failure; kept while a retry runs, so notes do not flicker. */
export function useFailure(q: Answer): ApiError | undefined {
  const [last, setLast] = useState<unknown>(null);
  if (q.error && q.error !== last) setLast(q.error);
  if (!q.error && q.errorUpdatedAt <= q.dataUpdatedAt) return undefined;
  const error = q.error ?? last;
  return isApiError(error) ? error : { kind: "unreachable" };
}

/** Follows one environment's registration; sources are polled until the result is in. */
export function useRegistrationProgress(a: {
  environment: string;
  follow?: FollowedApplication[];
  since?: string;
}): Progress {
  const list = useQuery(environmentsQuery());
  const env = list.data?.items.find((e) => e.name === a.environment);
  const [finished, setFinished] = useState(false);

  const sources = useQuery({
    ...sourcesQuery(a.environment),
    enabled: env !== undefined,
    refetchInterval: finished ? false : SOURCES_POLL_MS,
  });
  const ref = env?.latestAttempt ?? env?.baseline;
  // No analysis query exists at all until there is a ref to read.
  const [summary] = useQueries({ queries: (ref ? [ref.id] : []).map((id) => analysisQuery(id)) });
  const reasons = useQuery(reasonsQuery());

  const listError = useFailure(list);
  const sourcesError = useFailure(sources);
  const now = useClock(list.dataUpdatedAt);

  const notFound =
    sourcesError?.kind === "http" && sourcesError.status === 404 && sourcesError.problem?.code === "environment-not-found";
  const sourcesStatus =
    env === undefined ? "idle" : notFound ? "not-found" : sourcesError ? "error" : sources.data ? "ok" : "loading";
  const summaryStatus =
    summary === undefined ? "idle" : summary.data ? "ok" : summary.errorUpdatedAt > 0 ? "error" : "loading";

  const progress = progressOf({
    environment: a.environment,
    ...(list.data && { list: list.data }),
    ...(listError && { listError }),
    ...(sources.data && { sources: sources.data }),
    sourcesStatus,
    ...(sourcesError && env && { sourcesError }),
    ...(summary?.data && { summary: summary.data }),
    ...(reasons.data && { levels: reasons.data }),
    summaryStatus,
    follow: a.follow ?? [],
    ...(a.since !== undefined && { since: a.since }),
    now,
  });
  if (progress.finished !== finished) setFinished(progress.finished);
  return progress;
}
