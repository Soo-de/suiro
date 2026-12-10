import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { useOutletContext } from "react-router";
import { analysisQuery } from "../../api/queries";
import { classify, layersOf, type LayersCell } from "../../lib/status";
import type { ShellContext } from "../../shell/environment-shell";
import { HeaderCard, type HeaderState } from "./header-card";
import { loadErrorText } from "./model";
import "./overview.css";

const CLOCK_TICK_MS = 30_000;

/** The current time, refreshed every 30 s and never older than `atLeast`: it drives relative times. */
function useNow(atLeast: number): Date {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const id = setInterval(() => setNow(new Date()), CLOCK_TICK_MS);
    return () => clearInterval(id);
  }, []);
  return useMemo(() => (atLeast > now.getTime() ? new Date(atLeast) : now), [now, atLeast]);
}

export function OverviewPage() {
  const { name, env, list } = useOutletContext<ShellContext>();
  const now = useNow(list.dataUpdatedAt);
  const status = env && classify(env);
  const baselineRef = status && "baseline" in status ? status.baseline : undefined;
  const baseline = useQuery({ ...analysisQuery(baselineRef?.id ?? 0), enabled: baselineRef !== undefined });

  // A refetch clears the error of a query without data; the last failure keeps the card up until it answers.
  const needed = !env ? list : baselineRef ? baseline : undefined;
  const failed = needed !== undefined && !needed.data && needed.errorUpdatedAt > 0;
  const [lastError, setLastError] = useState<unknown>(null);
  if (needed?.error && needed.error !== lastError) setLastError(needed.error);

  const inFlight = useRef(false);
  async function retry() {
    if (inFlight.current) return;
    inFlight.current = true;
    try {
      await Promise.all([list, baseline].filter((q) => q.isError).map((q) => q.refetch({ cancelRefetch: false })));
    } finally {
      inFlight.current = false;
    }
  }

  const header: HeaderState = env ? { kind: "listed", env } : failed ? { kind: "not-loaded" } : { kind: "loading" };
  let layers: LayersCell;
  if (env && !baselineRef) layers = { kind: "none-yet" };
  else if (env && baseline.data) layers = layersOf(baseline.data);
  else layers = failed ? { kind: "unknown" } : { kind: "skeleton" };

  return (
    <div className="ov">
      <div className="ov-title">
        <h1>Overview</h1>
      </div>
      <HeaderCard name={name} state={header} layers={layers} now={now} />
      {failed ? (
        <div className="ov-card ov-error" role="alert">
          <p className="ov-error-title">Could not load this analysis.</p>
          <p className="ov-muted">{loadErrorText(lastError)}</p>
          <button type="button" className="ov-button" onClick={() => void retry()}>
            Retry
          </button>
        </div>
      ) : !env ? (
        <>
          <h2>What was read</h2>
          <div className="ov-block ov-block-sources" aria-hidden="true" />
          <h2>Result</h2>
          <div className="ov-block ov-block-result" aria-hidden="true" />
        </>
      ) : null}
    </div>
  );
}
