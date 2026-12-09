import { useQueries, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router";
import { isApiError } from "../../api/errors";
import { usePermissions } from "../../app/permissions";
import { analysisQuery, environmentsQuery } from "../../api/queries";
import type { AnalysisSummary } from "../../api/types";
import { formatClock, formatWhen } from "../../lib/time";
import { removePendingRegistrations, usePendingRegistrations } from "../../registrations/pending";
import { EnvironmentRow } from "./environment-row";
import { ClearIcon, RefreshIcon, SearchIcon } from "./icons";
import {
  FILTERS,
  environmentRow,
  waitingRow,
  matchesFilter,
  matchesQuery,
  parseFilter,
  type Filter,
  type Row,
  type SummaryState,
} from "./model";
import { EmptyBlock, NoMatchBlock, SkeletonRows, Strip } from "./page-states";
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
  // The clock ticks every 30 s but polls land in between: never format against a time older than the data.
  const clock = useNow();
  const now = useMemo(
    () => (list.dataUpdatedAt > clock.getTime() ? new Date(list.dataUpdatedAt) : clock),
    [clock, list.dataUpdatedAt],
  );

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

  const pending = usePendingRegistrations();
  const rows: Row[] = useMemo(() => {
    const byId = new Map(ids.map((id, i) => [id, summaryState(summaries[i]!)]));
    const listed = (items ?? []).map((env) => environmentRow(env, env.baseline && byId.get(env.baseline.id), now));
    if (items === undefined) return listed;
    const names = new Set(items.map((env) => env.name));
    return [...listed, ...pending.filter((p) => !names.has(p.environment)).map((p) => waitingRow(p, now))];
  }, [items, ids, summaries, pending, now]);

  // A registration is done waiting once the server's list contains its environment.
  useEffect(() => {
    if (items) removePendingRegistrations(items.map((env) => env.name));
  }, [items, list.dataUpdatedAt]);

  const [sortEpoch, setSortEpoch] = useState(0);
  const ordered = useRowOrder(rows, shown, sortEpoch);

  // The last failure is kept while a retry runs, so the strip does not flicker with every poll.
  const [lastError, setLastError] = useState<unknown>(null);
  if (list.error && list.error !== lastError) setLastError(list.error);
  const failed = list.isError || (!answered && list.errorUpdatedAt > 0);

  const { canRegister } = usePermissions();
  const empty = shown && rows.length === 0;

  // Filter and search live in the URL: a filter change is a history step, typing replaces the entry.
  const [params, setParams] = useSearchParams();
  const filter = parseFilter(params.get("filter"));
  const query = params.get("q") ?? "";
  const searchRef = useRef<HTMLInputElement>(null);
  const allRef = useRef<HTMLButtonElement>(null);
  function setFilter(next: Filter) {
    setParams((p) => {
      const n = new URLSearchParams(p);
      if (next === "all") n.delete("filter");
      else n.set("filter", next);
      return n;
    });
  }
  function setQuery(next: string) {
    setParams(
      (p) => {
        const n = new URLSearchParams(p);
        if (next === "") n.delete("q");
        else n.set("q", next);
        return n;
      },
      { replace: true },
    );
  }
  function clearSearch() {
    setQuery("");
    searchRef.current?.focus();
  }
  function showAll() {
    setFilter("all");
    allRef.current?.focus();
  }
  const visible = ordered.filter((r) => matchesFilter(r, filter) && matchesQuery(r, query));

  // Keeps keyboard users in place when the focused element leaves the list (D28): focus goes to the first
  // focusable element at or after that row's position, else the last one before it, else the search box.
  const listRef = useRef<HTMLUListElement>(null);
  const focusRow = useRef<number | null>(null);
  useLayoutEffect(() => {
    if (focusRow.current === null) return;
    const rowsEls = [...(listRef.current?.children ?? [])];
    const active = document.activeElement;
    if (active && active !== document.body) {
      const at = rowsEls.findIndex((li) => li.contains(active));
      focusRow.current = at >= 0 ? at : null;
      return;
    }
    const from = focusRow.current;
    focusRow.current = null;
    const focusable = (li: Element | undefined) => li?.querySelector<HTMLElement>("a[href], button") ?? null;
    let target: HTMLElement | null = null;
    for (let i = from; i < rowsEls.length && !target; i++) target = focusable(rowsEls[i]);
    for (let i = Math.min(from, rowsEls.length) - 1; i >= 0 && !target; i--) target = focusable(rowsEls[i]);
    (target ?? searchRef.current)?.focus();
  });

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
                  <button
                      key={f.id}
                      ref={f.id === "all" ? allRef : undefined}
                      type="button"
                      aria-pressed={f.id === filter}
                      onClick={() => setFilter(f.id)}
                    >
                    {f.label}
                  </button>
                ))}
              </div>
              <div className="env-spacer" />
            </div>
            <div className="env-search">
              <SearchIcon />
              <input
                ref={searchRef}
                aria-label="Search environments"
                placeholder="Search environments"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Escape") setQuery("");
                }}
              />
              {query !== "" && (
                <button type="button" className="env-clear" aria-label="Clear search" onClick={clearSearch}>
                  <ClearIcon />
                </button>
              )}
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
              {!shown ? (
                <SkeletonRows />
              ) : visible.length === 0 ? (
                <NoMatchBlock query={query} filter={filter} onClearSearch={clearSearch} onShowAll={showAll} />
              ) : (
                <ul
                  ref={listRef}
                  className="env-list"
                  aria-label="Environments"
                  onFocus={(e) => {
                    const at = [...e.currentTarget.children].findIndex((li) => li.contains(e.target as Node));
                    focusRow.current = at >= 0 ? at : null;
                  }}
                  onBlur={(e) => {
                    // A blur of a still-attached element is the user moving on; a removed element is not.
                    if ((e.target as Node).isConnected) focusRow.current = null;
                  }}
                >
                  {visible.map((row) => (
                    <EnvironmentRow key={row.name} row={row} now={now} onDismiss={(name) => removePendingRegistrations([name])} />
                  ))}
                </ul>
              )}
            </div>
            {shown && (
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
