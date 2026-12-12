import type { ReactNode } from "react";
import type { AnalysisSummary, RegisteredSource } from "../../api/types";
import { FailedIcon, PartialIcon } from "../../components/icons";
import {
  advice,
  explainFailure,
  explainNoWorkloads,
  explainProblem,
  isPartialCause,
  noWorkloadSources,
  type Explanation,
  type Levels,
} from "../../lib/reasons";
import { formatCount, type Classified } from "../../lib/status";
import { formatWhen } from "../../lib/time";
import { commitOf } from "./model";

const MAX_CAUSES = 3;

function Strip({ tone, children }: { tone: "failed" | "partial"; children: ReactNode }) {
  return (
    <div className={`ov-strip ov-strip-${tone}`}>
      {tone === "failed" ? <FailedIcon /> : <PartialIcon />}
      <div className="ov-stack">{children}</div>
    </div>
  );
}

/** The advice and collector message under a problem line, each only when there is one. */
function Below({ e }: { e: Explanation }) {
  const line = advice(e);
  return (
    <>
      {line && <span>{line}</span>}
      {e.detail && <span className="ov-muted">{e.detail}</span>}
    </>
  );
}

/** Why the failed attempt failed; nothing while that is loading. */
function attemptCause(attempt: { data: AnalysisSummary | undefined; failed: boolean }): Explanation | undefined {
  if (attempt.data) return explainFailure(attempt.data.problems);
  return attempt.failed ? { what: "The cause could not be loaded." } : undefined;
}

type Sources = readonly RegisteredSource[] | undefined;

function PartialStrip(props: { data: AnalysisSummary; sources: Sources; levels: Levels | undefined }) {
  const { data, sources, levels } = props;
  const causes = data.problems.filter((p) => isPartialCause(levels, p.reason));
  const more = causes.length - MAX_CAUSES;
  return (
    <Strip tone="partial">
      <span>
        <strong>The result is partial.</strong> Paths that an incomplete input reaches are shown as unknown.
      </span>
      {causes.slice(0, MAX_CAUSES).map((p, i) => {
        const e = explainProblem(p, sources?.find((s) => s.id === p.subject), "overview");
        return (
          <div key={i} className="ov-stack">
            <span>
              <span className="ov-medium">{p.subject}</span>
              {" · "}
              {e.what}
            </span>
            <Below e={e} />
          </div>
        );
      })}
      {more > 0 && <span className="ov-muted">{`and ${formatCount(more)} more`}</span>}
    </Strip>
  );
}

/** The decision-16 strip: which analysis failed and when, its cause (absent while loading), then `closing`. */
function FailedStrip(props: { which: "first" | "latest"; when: string; cause: Explanation | undefined; closing: string }) {
  const { which, when, cause, closing } = props;
  return (
    <Strip tone="failed">
      <span>
        <strong>{`The ${which} analysis failed · ${when}.`}</strong> {cause && `${cause.what} `}
        {closing}
      </span>
      {cause && <Below e={cause} />}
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
  sources: Sources;
  levels: Levels | undefined;
  now: Date;
}) {
  const { status, data, attempt, sources, levels, now } = props;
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
  const empty = data && noWorkloadSources(data, levels);
  if (empty) {
    const e = explainNoWorkloads(empty);
    result = (
      <Strip tone="partial">
        <span>
          <strong>{e.what}</strong> {advice(e)}
        </span>
      </Strip>
    );
  } else if (data && "baseline" in status && status.baseline.status === "partial") {
    result = <PartialStrip data={data} sources={sources} levels={levels} />;
  }
  return (
    <>
      {failure}
      {result}
    </>
  );
}
