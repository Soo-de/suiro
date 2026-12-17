import { useQuery } from "@tanstack/react-query";
import { useOutletContext } from "react-router";
import { analysisQuery, reasonsQuery, SOURCES_POLL_MS, sourcesQuery } from "../../api/queries";
import { LoadError } from "../../components/load-error";
import { PageTitle } from "../../components/page-title";
import { commitOf } from "../../lib/commit";
import { classify, layersOf, type LayersCell } from "../../lib/status";
import { formatWhen } from "../../lib/time";
import { useLoadError } from "../../lib/use-load-error";
import { useNow } from "../../lib/use-now";
import { usePageNotice } from "../../lib/use-page-notice";
import { useRetryFailed } from "../../lib/use-retry-failed";
import { RegistrationProgress } from "../../registrations/progress";
import type { ShellContext } from "../../shell/environment-shell";
import { HeaderCard, type HeaderState } from "./header-card";
import { ResultSection } from "./result-section";
import { SourcesSection } from "./sources-section";
import { Strips } from "./strips";
import "./overview.css";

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

  const notice = usePageNotice([list, sources], env ? (baselineRef ?? null) : undefined, now);

  const header: HeaderState = env ? { kind: "listed", env } : failed ? { kind: "not-loaded" } : { kind: "loading" };
  let layers: LayersCell;
  if (env && !baselineRef) layers = { kind: "none-yet" };
  else if (env && baseline.data) layers = layersOf(baseline.data);
  else layers = failed ? { kind: "unknown" } : { kind: "skeleton" };

  let body;
  if (failed) {
    body = <LoadError title="Could not load this analysis." error={error} onRetry={retry} />;
  } else if (!status) {
    // Loading: each section shows its own skeleton.
    body = (
      <>
        <SourcesSection environment={name} now={now} onRetry={retry} />
        <ResultSection environment={name} />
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
        {/* Nor does the card show before it is known whether there is any application. */}
        {status.kind === "reading" && (sources.data ? sources.data.items.length > 0 : sourcesError !== undefined) && (
          <>
            <h2>Progress</h2>
            <div className="ui-card ov-pad">
              <RegistrationProgress environment={name} />
            </div>
            <p className="ui-muted ov-after-card">This page updates by itself.</p>
          </>
        )}
        <SourcesSection
          environment={name}
          data={sources.data}
          error={sourcesError}
          waiting={status.kind === "reading"}
          now={now}
          onRetry={retry}
        />
        {baselineRef && <ResultSection environment={name} data={baseline.data} stale={stale} />}
      </>
    );
  }

  return (
    <div className="ov">
      <PageTitle title="Overview" notice={notice} />
      <HeaderCard name={name} state={header} layers={layers} now={now} />
      {body}
    </div>
  );
}
