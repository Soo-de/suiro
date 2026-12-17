import type { ReactNode } from "react";
import type { AnalysisProblem, AnalysisSummary, RegisteredSource } from "../api/types";
import { commitOf } from "../lib/commit";
import { advice, explainNoWorkloads, explainProblem, isPartialCause, type Explanation, type Levels } from "../lib/reasons";
import { sourceName } from "../lib/source-name";
import { formatCount, type Classified } from "../lib/status";
import { formatWhen } from "../lib/time";
import { FailedIcon, PartialIcon, VerdictIcon } from "./icons";
import "./page.css";

const MAX_CAUSES = 3;

/** A framed note above a page's content; the icon carries the tone besides its colour. */
export function Strip({ tone, children }: { tone: "failed" | "partial" | "unknown"; children: ReactNode }) {
  return (
    <div className={`ui-strip ui-strip-${tone}`}>
      {tone === "failed" ? <FailedIcon /> : tone === "partial" ? <PartialIcon /> : <VerdictIcon verdict="unknown" />}
      <div className="ui-stack">{children}</div>
    </div>
  );
}

/** The advice and collector message under a problem line, each only when there is one. */
function Below({ e }: { e: Explanation }) {
  const line = advice(e);
  return (
    <>
      {line && <span>{line}</span>}
      {e.detail && <span className="ui-muted">{e.detail}</span>}
    </>
  );
}

/**
 * Which analysis failed, when, its cause (absent while loading) and what that leaves on screen. `data` is the
 * older result being shown, once loaded; `children` follow the closing sentence.
 */
export function FailedStrip(props: {
  status: Extract<Classified, { kind: "failed-first" | "failed-older" }>;
  data?: AnalysisSummary | undefined;
  now: Date;
  cause?: Explanation | undefined;
  children?: ReactNode;
}) {
  const { status, data, now, cause, children } = props;
  let closing = "There is no result to show yet.";
  if (status.kind === "failed-older") {
    const commit = data && commitOf(data);
    const shown = `${formatWhen(status.baseline.createdAt, now)}${commit ? ` (commit ${commit})` : ""}`;
    closing = `Showing the result from ${shown}. Changes since then have not been checked.`;
  }
  const which = status.kind === "failed-first" ? "first" : "latest";
  return (
    <Strip tone="failed">
      <span>
        <strong>{`The ${which} analysis failed · ${formatWhen(status.attempt.createdAt, now)}.`}</strong>{" "}
        {cause && `${cause.what} `}
        {closing}
      </span>
      {cause && <Below e={cause} />}
      {children}
    </Strip>
  );
}

/** The strip of a partial result; `children` say why or where to look. */
export function PartialStrip({ children }: { children?: ReactNode }) {
  return (
    <Strip tone="partial">
      <span>
        <strong>The result is partial.</strong> Paths that an incomplete input reaches are shown as unknown.
      </span>
      {children}
    </Strip>
  );
}

/** The problems that make a result partial: the first three in words, the rest counted. */
export function PartialCauses(props: {
  problems: readonly AnalysisProblem[];
  levels: Levels | undefined;
  sources?: readonly RegisteredSource[] | undefined;
  where: "overview" | "elsewhere";
  environment: string;
}) {
  const { problems, levels, sources, where, environment } = props;
  const causes = problems.filter((p) => isPartialCause(levels, p.reason));
  const more = causes.length - MAX_CAUSES;
  return (
    <>
      {causes.slice(0, MAX_CAUSES).map((p, i) => {
        const e = explainProblem(p, sources?.find((s) => s.id === p.subject), where, environment);
        return (
          <div key={i} className="ui-stack">
            <span>
              <span className="ui-medium">{sourceName(p.subject, environment)}</span>
              {" · "}
              {e.what}
            </span>
            <Below e={e} />
          </div>
        );
      })}
      {more > 0 && <span className="ui-muted">{`and ${formatCount(more)} more`}</span>}
    </>
  );
}

/** That the sources `ids` were read and hold no workloads. */
export function NoWorkloadsLine({ ids }: { ids: readonly string[] }) {
  const e = explainNoWorkloads(ids);
  return (
    <span>
      <strong>{e.what}</strong> {advice(e)}
    </span>
  );
}
