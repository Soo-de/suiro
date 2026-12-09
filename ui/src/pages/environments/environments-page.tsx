import { useQueries, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { isApiError } from "../../api/errors";
import { usePermissions } from "../../app/permissions";
import { analysisQuery, environmentsQuery } from "../../api/queries";
import type { AnalysisSummary } from "../../api/types";
import { formatClock, formatWhen } from "../../lib/time";
import { EnvironmentRow } from "./environment-row";
import { RefreshIcon, SearchIcon } from "./icons";
import { FILTERS, environmentRow, type Row, type SummaryState } from "./model";
import { EmptyBlock, SkeletonRows, Strip } from "./page-states";
import { Sidebar } from "./sidebar";
import { useRowOrder } from "./use-row-order";
import "./environments.css";

const CLOCK_TICK_MS = 30_000;
// A summary that has not settled this long after the list answered no longer holds the first view back (D6).
const FIRST_VIEW_GRACE_MS = 3000;

function summaryState(q: UseQueryResult<AnalysisSummary>): SummaryState {
  if (q.isSuccess) return { status: "success", data: q.data };
  return q.isError ? { status: "error" } : { status: "pending" };
}

/** The current time, refreshed every 30 s: it drives relative times and the Waiting hint. */
function useNow(): Date {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const id = setInterval(() => setNow(new Date()), CLOCK_TICK_MS);
    return () => clearInterval(id);
  }, []);
  return now;
}

function updatedText(at: number, now: Date): string {
  const d = new Date(at);
  const when = formatWhen(d.toISOString(), now);
  return `Updated ${when.startsWith("today ") ? formatClock(d) : when}`;
}

function errorMessage(error: unknown, hasData: boolean): string {
  const base =
    isApiError(error) && error.kind === "http"
      ? `The Suiro server returned an error (HTTP ${error.status}).`
      : "Can't reach the Suiro server.";
  return hasData ? `${base} The list may be out of date.` : base;
}

export function EnvironmentsPage() {
  const queryClient = useQueryClient();
  const list = useQuery(environmentsQuery());
  const items = list.data?.items;
  const answered = items !== undefined;
  const now = useNow();

  const ids = useMemo(() => {
    const seen = new Set<number>();
    for (const env of items ?? []) if (env.baseline) seen.add(env.baseline.id);
    return [...seen];
  }, [items]);
  const summaries = useQueries({ queries: ids.map((id) => analysisQuery(id)) });
  const settled = summaries.every((q) => !q.isPending);

  // The first view is shown once and then stays; later changes arrive in place.
  const [shown, setShown] = useState(false);
  const [graceOver, setGraceOver] = useState(false);
  useEffect(() => {
    if (!answered) return;
    const id = setTimeout(() => setGraceOver(true), FIRST_VIEW_GRACE_MS);
    return () => clearTimeout(id);
  }, [answered]);
  if (!shown && answered && (settled || graceOver)) setShown(true);

  const rows: Row[] = useMemo(() => {
    const byId = new Map(ids.map((id, i) => [id, summaryState(summaries[i]!)]));
    return (items ?? []).map((env) => environmentRow(env, env.baseline && byId.get(env.baseline.id), now));
  }, [items, ids, summaries, now]);

  const [sortEpoch, setSortEpoch] = useState(0);
  const ordered = useRowOrder(rows, shown, sortEpoch);

  // The last failure is kept while a retry runs, so the strip does not flicker with every poll.
  const [lastError, setLastError] = useState<unknown>(null);
  if (list.error && list.error !== lastError) setLastError(list.error);
  const failed = list.isError || (!answered && list.errorUpdatedAt > 0);

  const { canRegister } = usePermissions();
  const empty = shown && rows.length === 0;

  const inFlight = useRef(false);
  async function reload(resort: boolean) {
    if (inFlight.current || list.isFetching) return;
    inFlight.current = true;
    try {
      const errored = ids.filter((id) => queryClient.getQueryState(["analysis", id])?.status === "error");
      const [result] = await Promise.all([
        list.refetch({ cancelRefetch: false }),
        ...errored.map((id) => queryClient.refetchQueries({ queryKey: ["analysis", id] })),
      ]);
      if (resort && result.isSuccess) setSortEpoch((e) => e + 1);
    } finally {
      inFlight.current = false;
    }
  }

  return (
    <div className="env-page">
      <Sidebar />
      <main className="env-main">
        {failed ? (
          <Strip message={errorMessage(lastError, answered)} onRetry={() => void reload(false)} />
        ) : (
          <div className="env-slot" aria-hidden="true" />
        )}
        {empty ? (
          <>
            <div className="env-header-only">
              <h1>Environments</h1>
            </div>
            <EmptyBlock canRegister={canRegister} />
          </>
        ) : (
          <>
            <div className="env-header">
              <h1>Environments</h1>
              <div className="env-filters" role="group" aria-label="Filter environments">
                {FILTERS.map((f) => (
                  <button key={f.id} type="button" aria-pressed={f.id === "all"}>
                    {f.label}
                  </button>
                ))}
              </div>
              <div className="env-spacer" />
            </div>
            <div className="env-search">
              <SearchIcon />
              <input aria-label="Search environments" placeholder="Search environments" />
            </div>
            <div className="env-card" aria-busy={shown ? undefined : "true"}>
              <div className="env-head" aria-hidden="true">
                <span>Name</span>
                <span>Layers</span>
                <span>Last analysis</span>
                <span>Paths</span>
                <span>Findings</span>
                <span />
              </div>
              {shown ? (
                <ul className="env-list" aria-label="Environments">
                  {ordered.map((row) => (
                    <EnvironmentRow key={row.name} row={row} now={now} onDismiss={() => {}} />
                  ))}
                </ul>
              ) : (
                <SkeletonRows />
              )}
            </div>
            {shown && ordered.length > 0 && (
              <div className="env-footer">
                <span className="env-updated">{updatedText(list.dataUpdatedAt, now)}</span>
                <button type="button" className="env-refresh" onClick={() => void reload(true)}>
                  <RefreshIcon />
                  Refresh
                </button>
              </div>
            )}
          </>
        )}
      </main>
    </div>
  );
}
