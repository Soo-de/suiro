import { Link } from "react-router";
import type { AnalysisSummary, Finding, Verdict } from "../../api/types";
import { PathsBar } from "../../components/status";
import { withFilter } from "../../lib/path-filter";
import { countsOf, formatCount, totalOf } from "../../lib/status";
import { environmentPath } from "../../shell/navigation";
import { findingLabel, unexaminedText } from "./model";

const MAX_FINDINGS = 20;

function Paths({ data, environment }: { data: AnalysisSummary; environment: string }) {
  const counts = countsOf(data);
  const pathname = environmentPath(environment, "paths");
  // A verdict with no path has nothing to lead to.
  const to = (v: Verdict) =>
    counts[v] > 0 ? { pathname, search: `?${withFilter(new URLSearchParams(), { verdict: [v] })}` } : undefined;
  return (
    <div className="ov-part">
      <span className="ov-lb">Paths</span>
      {totalOf(counts) === 0 ? (
        <span className="ui-muted">No paths</span>
      ) : (
        <>
          <PathsBar counts={counts} size="page" legend={{ to }} />
          <Link className="ui-self-start" to={pathname}>
            View paths
          </Link>
        </>
      )}
    </div>
  );
}

function Kind({ finding }: { finding: Finding }) {
  const { text, note } = findingLabel(finding);
  return (
    <span role="cell" title={note ? `${text} · ${note}` : text}>
      {text}
      {note && <span className="ui-muted">{` · ${note}`}</span>}
    </span>
  );
}

function Findings({ findings }: { findings: Finding[] }) {
  const more = findings.length - MAX_FINDINGS;
  return (
    <div className="ov-part">
      <span className="ov-lb">{`Findings · ${formatCount(findings.length)}`}</span>
      {findings.length === 0 ? (
        <span className="ui-muted">No findings.</span>
      ) : (
        <div className="ov-findings ov-table" role="table" aria-label="Findings">
          <div className="ov-row ov-findings-row ov-row-head" role="row">
            <span role="columnheader">Rule</span>
            <span role="columnheader">Subject</span>
            <span role="columnheader">Kind</span>
          </div>
          {findings.slice(0, MAX_FINDINGS).map((f, i) => (
            // Rule and subject need not be unique, and the list of one analysis never reorders.
            <div key={i} className="ov-row ov-findings-row" role="row">
              <span className="ov-mono" role="cell" title={f.rule}>
                {f.rule}
              </span>
              <span className="ov-mono" role="cell" title={f.subject}>
                {f.subject}
              </span>
              <Kind finding={f} />
            </div>
          ))}
        </div>
      )}
      {more > 0 && <span className="ui-muted">{`and ${formatCount(more)} more findings`}</span>}
    </div>
  );
}

function NotExamined({ values }: { values: string[] }) {
  return (
    <div className="ov-part">
      <span className="ov-lb">Not examined</span>
      <ul className="ov-list">
        {values.map((v) => {
          const { text, note } = unexaminedText(v);
          return (
            <li key={v}>
              {text}
              {note && <span className="ui-muted">{` · ${note}`}</span>}
            </li>
          );
        })}
      </ul>
      <span className="ui-muted">Allow does not mean traffic works; these parts were not checked.</span>
    </div>
  );
}

/**
 * The shown analysis: paths, findings and what was left unchecked. A skeleton while `data` is loading; `stale`
 * says which older analysis this is, when the latest one failed.
 */
export function ResultSection(props: {
  environment: string;
  data?: AnalysisSummary | undefined;
  stale?: string | undefined;
}) {
  const { environment, data, stale } = props;
  return (
    <>
      <div className="ov-section-title">
        <h2>Result</h2>
        {data && stale && <span className="ui-muted">{stale}</span>}
      </div>
      {data ? (
        <div className="ui-card">
          <Paths data={data} environment={environment} />
          <Findings findings={data.findings} />
          {data.unexamined.length > 0 && <NotExamined values={data.unexamined} />}
        </div>
      ) : (
        <div className="ov-block ov-block-result" aria-hidden="true" />
      )}
    </>
  );
}
