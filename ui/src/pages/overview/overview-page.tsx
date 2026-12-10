import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { useOutletContext } from "react-router";
import { analysisQuery, SOURCES_POLL_MS, sourcesQuery } from "../../api/queries";
import { classify, layersOf, type LayersCell } from "../../lib/status";
import { formatWhen } from "../../lib/time";
import type { ShellContext } from "../../shell/environment-shell";
import { HeaderCard, type HeaderState } from "./header-card";
import { commitOf, loadErrorText, useLoadError } from "./model";
import { ResultSection } from "./result-section";
import { SourcesSection } from "./sources-section";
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
  const status = env && classify(env);
  const baselineRef = status && "baseline" in status ? status.baseline : undefined;
  const baseline = useQuery({ ...analysisQuery(baselineRef?.id ?? 0), enabled: baselineRef !== undefined });
  const sources = useQuery({ ...sourcesQuery(name), refetchInterval: SOURCES_POLL_MS, enabled: env !== undefined });
  const now = useNow(Math.max(list.dataUpdatedAt, sources.dataUpdatedAt));

  // The page cannot do without the list and then the summary of the shown result.
  const listError = useLoadError(list);
  const baselineError = useLoadError(baseline);
  const error = !env ? listError : baselineRef ? baselineError : undefined;
  const failed = error !== undefined;

  const inFlight = useRef(false);
  async function retry() {
    if (inFlight.current) return;
    inFlight.current = true;
    try {
      await Promise.all(
        [list, baseline, sources].filter((q) => q.isError).map((q) => q.refetch({ cancelRefetch: false })),
      );
    } finally {
      inFlight.current = false;
    }
  }

  const header: HeaderState = env ? { kind: "listed", env } : failed ? { kind: "not-loaded" } : { kind: "loading" };
  let layers: LayersCell;
  if (env && !baselineRef) layers = { kind: "none-yet" };
  else if (env && baseline.data) layers = layersOf(baseline.data);
  else layers = failed ? { kind: "unknown" } : { kind: "skeleton" };

  let stale: string | undefined;
  if (status?.kind === "failed-older") {
    const commit = baseline.data && commitOf(baseline.data);
    stale = `Not current · from ${formatWhen(status.baseline.createdAt, now)}${commit ? ` · commit ${commit}` : ""}`;
  }

  return (
    <div className="ov">
      <div className="ov-title">
        <h1>Overview</h1>
      </div>
      <HeaderCard name={name} state={header} layers={layers} now={now} />
      {failed ? (
        <div className="ov-card ov-error" role="alert">
          <p className="ov-error-title">Could not load this analysis.</p>
          <p className="ov-muted">{loadErrorText(error)}</p>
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
      ) : (
        <>
          <SourcesSection
            sources={sources}
            waiting={status?.kind === "reading"}
            now={now}
            onRetry={() => void retry()}
          />
          {baselineRef && <ResultSection data={baseline.data} stale={stale} />}
        </>
      )}
    </div>
  );
}
