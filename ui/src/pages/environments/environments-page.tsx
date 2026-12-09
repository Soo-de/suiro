import { useQueries, useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";
import { analysisQuery, environmentsQuery } from "../../api/queries";
import type { AnalysisSummary } from "../../api/types";
import { EnvironmentRow } from "./environment-row";
import { SearchIcon } from "./icons";
import { FILTERS, environmentRow, type Row, type SummaryState } from "./model";
import { SkeletonRows } from "./page-states";
import { Sidebar } from "./sidebar";
import "./environments.css";

const CLOCK_TICK_MS = 30_000;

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

export function EnvironmentsPage() {
  const list = useQuery(environmentsQuery());
  const items = list.data?.items;
  const now = useNow();

  const ids = useMemo(() => {
    const seen = new Set<number>();
    for (const env of items ?? []) if (env.baseline) seen.add(env.baseline.id);
    return [...seen];
  }, [items]);
  const summaries = useQueries({ queries: ids.map((id) => analysisQuery(id)) });

  const settled = summaries.every((q) => !q.isPending);
  const shown = items !== undefined && settled;

  const rows: Row[] = useMemo(() => {
    const byId = new Map(ids.map((id, i) => [id, summaryState(summaries[i]!)]));
    return (items ?? []).map((env) => environmentRow(env, env.baseline && byId.get(env.baseline.id), now));
  }, [items, ids, summaries, now]);

  return (
    <div className="env-page">
      <Sidebar />
      <main className="env-main">
        <div className="env-slot" aria-hidden="true" />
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
              {rows.map((row) => (
                <EnvironmentRow key={row.name} row={row} now={now} onDismiss={() => {}} />
              ))}
            </ul>
          ) : (
            <SkeletonRows />
          )}
        </div>
      </main>
    </div>
  );
}
