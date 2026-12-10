import type { ReactNode } from "react";
import type { AnalysisSummary } from "../../api/types";
import { FailedIcon, PartialIcon } from "../../components/icons";
import { formatCount, type Classified } from "../../lib/status";
import { formatWhen } from "../../lib/time";
import { commitOf, hasNoWorkloads } from "./model";
import { causeText, isPartialCause } from "./reasons";

const MAX_CAUSES = 3;

function Strip({ tone, children }: { tone: "failed" | "partial"; children: ReactNode }) {
  return (
    <div className={`ov-strip ov-strip-${tone}`}>
      {tone === "failed" ? <FailedIcon /> : <PartialIcon />}
      <div className="ov-stack">{children}</div>
    </div>
  );
}

/** Why the failed attempt failed; empty while that is loading. A failed record names a cause only on timeout. */
function attemptCause(attempt: { data: AnalysisSummary | undefined; failed: boolean }): string {
  if (attempt.data) {
    const timedOut = attempt.data.problems.some((p) => p.reason === "analysis-timeout");
    return timedOut ? `${causeText("analysis-timeout")}.` : "The cause is in the server log.";
  }
  return attempt.failed ? "The cause could not be loaded." : "";
}

function PartialStrip({ data }: { data: AnalysisSummary }) {
  const causes = data.problems.filter((p) => isPartialCause(p.reason));
  const more = causes.length - MAX_CAUSES;
  return (
    <Strip tone="partial">
      <span>
        <strong>The result is partial.</strong> Paths that an incomplete input reaches are shown as unknown.
      </span>
      {causes.slice(0, MAX_CAUSES).map((p, i) => (
        <span key={i}>{`${causeText(p.reason)} · ${p.subject}`}</span>
      ))}
      {more > 0 && <span className="ov-muted">{`and ${formatCount(more)} more`}</span>}
    </Strip>
  );
}

/** The decision-16 strip: which analysis failed and when, its cause (empty while loading), then `closing`. */
function FailedStrip(props: { which: "first" | "latest"; when: string; cause: string; closing: string }) {
  const { which, when, cause, closing } = props;
  return (
    <Strip tone="failed">
      <span>
        <strong>{`The ${which} analysis failed · ${when}.`}</strong> {cause && `${cause} `}
        {closing}
      </span>
    </Strip>
  );
}

/**
 * What the reader must know before trusting the page: first that the latest analysis failed, then at most one
 * thing about the shown result (`data`, once loaded).
 */
export function Strips(props: {
  status: Classified;
  data: AnalysisSummary | undefined;
  attempt: { data: AnalysisSummary | undefined; failed: boolean };
  now: Date;
}) {
  const { status, data, attempt, now } = props;
  let failure: ReactNode = null;
  if (status.kind === "failed-first") {
    failure = (
      <FailedStrip
        which="first"
        when={formatWhen(status.attempt.createdAt, now)}
        cause={attemptCause(attempt)}
        closing="There is no result to show yet."
      />
    );
  } else if (status.kind === "failed-older") {
    const commit = data && commitOf(data);
    const shown = `${formatWhen(status.baseline.createdAt, now)}${commit ? ` (commit ${commit})` : ""}`;
    failure = (
      <FailedStrip
        which="latest"
        when={formatWhen(status.attempt.createdAt, now)}
        cause={attemptCause(attempt)}
        closing={`Showing the result from ${shown}. Changes since then have not been checked.`}
      />
    );
  }
  let result: ReactNode = null;
  if (data && hasNoWorkloads(data)) {
    result = (
      <Strip tone="partial">
        <span>
          <strong>No workloads were found in the sources read.</strong> Check the path.
        </span>
      </Strip>
    );
  } else if (data && "baseline" in status && status.baseline.status === "partial") {
    result = <PartialStrip data={data} />;
  }
  return (
    <>
      {failure}
      {result}
    </>
  );
}
