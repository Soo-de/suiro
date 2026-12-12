import { useQuery } from "@tanstack/react-query";
import { useOutletContext } from "react-router";
import { describeError } from "../../api/errors";
import { analysisQuery, reasonsQuery, SOURCES_POLL_MS, sourcesQuery } from "../../api/queries";
import { FailedIcon } from "../../components/icons";
import { classify, layersOf, type LayersCell } from "../../lib/status";
import { formatSince, formatWhen } from "../../lib/time";
import { useLoadError } from "../../lib/use-load-error";
import { useNow } from "../../lib/use-now";
import { RegistrationProgress } from "../../registrations/progress";
import type { ShellContext } from "../../shell/environment-shell";
import { HeaderCard, type HeaderState } from "./header-card";
import { commitOf, loadErrorText } from "./model";
import { ResultSection } from "./result-section";
import { SourcesSection } from "./sources-section";
import { Strips } from "./strips";
import { useArrivedAnalysis } from "./use-arrived-analysis";
import { useRetryFailed } from "./use-retry-failed";
import "./overview.css";

function LoadError({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  return (
    <div className="ov-card ov-error" role="alert">
      <div className="ov-error-head">
        <FailedIcon className="ov-error-icon" />
        <p className="ov-error-title">Could not load this analysis.</p>
      </div>
      <p className="ov-muted">{loadErrorText(error)}</p>
      <button type="button" className="ov-button" onClick={onRetry}>
        Retry
      </button>
    </div>
  );
}

export function OverviewPage() {
  const { name, env, list } = useOutletContext<ShellContext>();
  const status = env && classify(env);
  const baselineRef = status && "baseline" in status ? status.baseline : undefined;
  const attemptRef = status && "attempt" in status ? status.attempt : undefined;
  const baseline = useQuery({ ...analysisQuery(baselineRef?.id ?? 0), enabled: baselineRef !== undefined });
  const attempt = useQuery({ ...analysisQuery(attemptRef?.id ?? 0), enabled: attemptRef !== undefined });
  const sources = useQuery({ ...sourcesQuery(name), refetchInterval: SOURCES_POLL_MS, enabled: env !== undefined });
  // Not part of the load error or Retry: without the table every code counts as input level.
  const reasons = useQuery(reasonsQuery());
  const now = useNow(Math.max(list.dataUpdatedAt, sources.dataUpdatedAt));
  const retry = useRetryFailed([list, baseline, attempt, sources]);

  // The page cannot do without the list and then the summary of the shown result.
  const listError = useLoadError(list);
  const baselineError = useLoadError(baseline);
  const attemptError = useLoadError(attempt);
  const sourcesError = useLoadError(sources);
  const error = !env ? listError : baselineRef ? baselineError : undefined;
  const failed = error !== undefined;

  const arrived = useArrivedAnalysis(env ? (baselineRef ?? null) : undefined);
  // A failed poll leaves the last answer on screen, so say how old it is.
  const outdated = [list, sources].find((q) => q.data !== undefined && q.isError);
  const notice = outdated
    ? `${describeError(outdated.error)} Showing data from ${formatSince(outdated.dataUpdatedAt, now)}.`
    : arrived && `Updated to the analysis from ${formatWhen(arrived, now)}`;

  const header: HeaderState = env ? { kind: "listed", env } : failed ? { kind: "not-loaded" } : { kind: "loading" };
  let layers: LayersCell;
  if (env && !baselineRef) layers = { kind: "none-yet" };
  else if (env && baseline.data) layers = layersOf(baseline.data);
  else layers = failed ? { kind: "unknown" } : { kind: "skeleton" };

  let body;
  if (failed) {
    body = <LoadError error={error} onRetry={retry} />;
  } else if (!status) {
    // Loading: each section shows its own skeleton.
    body = (
      <>
        <SourcesSection now={now} onRetry={retry} />
        <ResultSection />
      </>
    );
  } else {
    let stale: string | undefined;
    if (status.kind === "failed-older") {
      const commit = baseline.data && commitOf(baseline.data);
      stale = `Not current · from ${formatWhen(status.baseline.createdAt, now)}${commit ? ` · commit ${commit}` : ""}`;
    }
    body = (
      <>
        <Strips
          status={status}
          data={baselineRef && baseline.data}
          attempt={{ data: attemptRef && attempt.data, failed: attemptError !== undefined }}
          sources={sources.data?.items}
          levels={reasons.data}
          now={now}
        />
        {/* An environment without applications has nothing to follow; its sources block says so. */}
        {status.kind === "reading" && sources.data?.items.length !== 0 && (
          <>
            <h2>Progress</h2>
            <div className="ov-card ov-pad">
              <RegistrationProgress environment={name} />
            </div>
            <p className="ov-muted ov-after-card">This page updates by itself.</p>
          </>
        )}
        <SourcesSection
          data={sources.data}
          error={sourcesError}
          waiting={status.kind === "reading"}
          now={now}
          onRetry={retry}
        />
        {baselineRef && <ResultSection data={baseline.data} stale={stale} />}
      </>
    );
  }

  return (
    <div className="ov">
      <div className="ov-title">
        <h1>Overview</h1>
        <span className="ov-muted" role="status">
          {notice}
        </span>
      </div>
      <HeaderCard name={name} state={header} layers={layers} now={now} />
      {body}
    </div>
  );
}
