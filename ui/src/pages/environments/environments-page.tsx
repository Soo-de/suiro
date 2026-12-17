import { useQueries, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { describeError, isApiError } from "../../api/errors";
import { usePermissions } from "../../app/permissions";
import { analysisKey, analysisQuery, environmentsQuery } from "../../api/queries";
import type { AnalysisSummary } from "../../api/types";
import { rememberListOrder } from "../../lib/list-order";
import { formatSince } from "../../lib/time";
import { useNavigate, useSearchParams } from "react-router";
import { focusOpener } from "../../registrations/opener";
import { registerSearch } from "../../registrations/panel-url";
import { removePendingRegistrations, usePendingRegistrations } from "../../registrations/pending";
import { EnvironmentRow } from "./environment-row";
import { ClearIcon, PlusIcon, RefreshIcon, SearchIcon } from "../../components/icons";
import {
  FILTERS,
  environmentRow,
  waitingRow,
  matchesFilter,
  matchesQuery,
  noMatchReason,
  parseFilter,
  type Row,
  type SummaryState,
} from "./model";
import { EmptyBlock, NoMatchBlock, SkeletonRows, Strip, UnavailableBlock } from "./page-states";
import { BrandFrame } from "./sidebar";
import { useFirstView } from "./use-first-view";
import { useFocusFallback } from "./use-focus-fallback";
import { useListUrlState } from "./use-list-url-state";
import { useNarrowerThan } from "./use-narrower-than";
import { useRowOrder } from "./use-row-order";
import "./environments.css";

const CLOCK_TICK_MS = 30_000;
const FILTER_BUTTONS_MIN_WIDTH = 520;

// Module-level, so useQueries keeps one combined (structurally shared) result between renders.
function summaryStates(queries: UseQueryResult<AnalysisSummary>[]): SummaryState[] {
  return queries.map((q) => {
    if (q.isSuccess) return { status: "success", data: q.data };
    return q.isError ? { status: "error" } : { status: "pending" };
  });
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

function errorMessage(error: unknown, hasData: boolean): string {
  const base = describeError(error);
  return hasData ? `${base} The list may be out of date.` : base;
}

/** Opens the register panel over this page. */
function RegisterButton() {
  const navigate = useNavigate();
  const [params] = useSearchParams();
  return (
    <button
      type="button"
      className="env-register"
      data-register-opener=""
      aria-label="Register an application"
      title="Register an application"
      onClick={(e) => {
        focusOpener(e);
        void navigate({ search: registerSearch(params, { step: "details" }) });
      }}
    >
      <PlusIcon />
      <span className="env-register-label">Register an application</span>
    </button>
  );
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
  const summaries = useQueries({ queries: ids.map((id) => analysisQuery(id)), combine: summaryStates });
  const shown = useFirstView(answered, summaries.every((q) => q.status !== "pending"));

  const pending = usePendingRegistrations();
  const rows: Row[] = useMemo(() => {
    const byId = new Map(ids.map((id, i) => [id, summaries[i]]));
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
  // The environment selector lists in this order too.
  const orderKey = ordered.map((r) => r.name).join("\n");
  useEffect(() => {
    if (orderKey !== "") rememberListOrder(orderKey.split("\n"));
  }, [orderKey]);

  // The last failure is kept while a retry runs, so the strip does not flicker with every poll.
  const [lastError, setLastError] = useState<unknown>(null);
  if (list.error && list.error !== lastError) setLastError(list.error);
  const failed = list.isError || (!answered && list.errorUpdatedAt > 0);
  // Nothing was ever loaded and the server does not answer: skeleton rows would wait for data that is not coming.
  const unavailable = failed && !answered;

  const { canRegister } = usePermissions();
  const empty = shown && rows.length === 0;

  const { filter, query, setFilter, setQuery } = useListUrlState();
  const searchRef = useRef<HTMLInputElement>(null);
  const allRef = useRef<HTMLButtonElement>(null);
  const selectRef = useRef<HTMLSelectElement>(null);
  function clearSearch() {
    setQuery("");
    searchRef.current?.focus();
  }
  function showAll() {
    setFilter("all");
    // Only one of the two filter controls is rendered.
    (allRef.current ?? selectRef.current)?.focus();
  }
  // Below this the filter buttons no longer fit beside the title, even with Register as an icon.
  const [headerRef, compactFilters] = useNarrowerThan(FILTER_BUTTONS_MIN_WIDTH);
  const visible = ordered.filter((r) => matchesFilter(r, filter) && matchesQuery(r, query));

  const noMatch = visible.length === 0 ? noMatchReason(query, filter) : null;

  const listRef = useRef<HTMLUListElement>(null);
  const focusHandlers = useFocusFallback(listRef, searchRef);

  const inFlight = useRef(false);
  async function reload(resort: boolean) {
    if (inFlight.current || list.isFetching) return;
    inFlight.current = true;
    try {
      const errored = ids.filter((id) => queryClient.getQueryState(analysisKey(id))?.status === "error");
      const [result] = await Promise.all([
        list.refetch({ cancelRefetch: false }),
        ...errored.map((id) => queryClient.refetchQueries({ queryKey: analysisKey(id) })),
      ]);
      if (resort && result.isSuccess) setSortEpoch((e) => e + 1);
    } finally {
      inFlight.current = false;
    }
  }

  return (
    <BrandFrame mainClassName="env-main">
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
          <div className="env-header" ref={headerRef}>
            <h1>Environments</h1>
            {compactFilters ? (
              <select
                ref={selectRef}
                className="env-filter-select"
                aria-label="Filter environments"
                value={filter}
                onChange={(e) => setFilter(parseFilter(e.target.value))}
              >
                {FILTERS.map((f) => (
                  <option key={f.id} value={f.id}>
                    {f.label}
                  </option>
                ))}
              </select>
            ) : (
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
            )}
            <div className="env-spacer" />
            {canRegister && <RegisterButton />}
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
          {/* The box's width decides the table's layout: a container query cannot restyle the container itself. */}
          <div className="env-card-box">
            <div className="ui-card env-card" aria-busy={shown || unavailable ? undefined : "true"}>
              <div className="env-head" aria-hidden="true">
                <span>Name</span>
                <span>Layers</span>
                <span>Last analysis</span>
                <span>Paths</span>
                <span>Findings</span>
                <span />
              </div>
              {unavailable ? (
                <UnavailableBlock answered={isApiError(lastError) && lastError.kind === "http"} />
              ) : !shown ? (
                <SkeletonRows />
              ) : noMatch ? (
                <NoMatchBlock reason={noMatch} onClearSearch={clearSearch} onShowAll={showAll} />
              ) : (
                <ul ref={listRef} className="env-list" aria-label="Environments" {...focusHandlers}>
                  {visible.map((row) => (
                    <EnvironmentRow key={row.name} row={row} now={now} onDismiss={(name) => removePendingRegistrations([name])} />
                  ))}
                </ul>
              )}
            </div>
          </div>
          {shown && (
            <div className="env-footer">
              <span className="env-updated">{`Updated ${formatSince(list.dataUpdatedAt, now)}`}</span>
              <button type="button" className="env-refresh" onClick={() => void reload(true)}>
                <RefreshIcon />
                Refresh
              </button>
            </div>
          )}
        </>
      )}
    </BrandFrame>
  );
}
