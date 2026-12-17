import type { ReactNode } from "react";
import type { AnalysisSummary, RegisteredSource } from "../../api/types";
import { FailedStrip, NoWorkloadsLine, PartialCauses, PartialStrip, Strip } from "../../components/analysis-strips";
import { explainFailure, noWorkloadSources, type Explanation, type Levels } from "../../lib/reasons";
import type { Classified } from "../../lib/status";

/** Why the failed attempt failed; nothing while that is loading. */
function attemptCause(attempt: { data: AnalysisSummary | undefined; failed: boolean }): Explanation | undefined {
  if (attempt.data) return explainFailure(attempt.data.problems);
  return attempt.failed ? { what: "The cause could not be loaded." } : undefined;
}

/**
 * What the reader must know before trusting the page: first that the latest analysis failed, then at most one
 * thing about the shown result (`data`, once loaded).
 */
export function Strips(props: {
  status: Classified;
  data: AnalysisSummary | undefined;
  attempt: { data: AnalysisSummary | undefined; failed: boolean };
  sources: readonly RegisteredSource[] | undefined;
  levels: Levels | undefined;
  now: Date;
}) {
  const { status, data, attempt, sources, levels, now } = props;
  const failure =
    status.kind === "failed-first" || status.kind === "failed-older" ? (
      <FailedStrip status={status} data={data} now={now} cause={attemptCause(attempt)} />
    ) : null;
  let result: ReactNode = null;
  const empty = data && noWorkloadSources(data, levels);
  if (empty) {
    result = (
      <Strip tone="partial">
        <NoWorkloadsLine ids={empty} />
      </Strip>
    );
  } else if (data && "baseline" in status && status.baseline.status === "partial") {
    result = (
      <PartialStrip>
        <PartialCauses problems={data.problems} levels={levels} sources={sources} where="overview" environment={data.environment} />
      </PartialStrip>
    );
  }
  return (
    <>
      {failure}
      {result}
    </>
  );
}
