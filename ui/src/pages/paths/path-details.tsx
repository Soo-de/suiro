import { useQuery } from "@tanstack/react-query";
import { Fragment, type Ref } from "react";
import { Link } from "react-router";
import { problemCode } from "../../api/errors";
import { pathDetailQuery, sourcesQuery } from "../../api/queries";
import type { AnalysisProblem, AnalysisSummary, ClusterProfile, Endpoint, Path, PathDetail, PathKey, PathRef, RegisteredSource } from "../../api/types";
import { LoadError } from "../../components/load-error";
import { UnexaminedList } from "../../components/unexamined-list";
import { VerdictMark } from "../../components/verdict-mark";
import { endpointIndex, endpointQualifier } from "../../lib/endpoints";
import { keyOf } from "../../lib/open-path";
import { sourceName } from "../../lib/source-name";
import { advice, explainProblem, orderByLevel, reasonLabel, type Levels } from "../../lib/reasons";
import { useLoadError } from "../../lib/use-load-error";
import { useRetryFailed } from "../../lib/use-retry-failed";
import { environmentPath } from "../../shell/navigation";
import { answerOf, endNames, type Ends } from "./chain";
import { Fold } from "./fold";
import { GateChain } from "./gate-chain";
import { splitEnd } from "./model";
import { Place } from "./place";
import type { usePathsUrl } from "./use-paths-url";

type Url = ReturnType<typeof usePathsUrl>;
type Shown = { key: PathKey; verdict: string | undefined; reasons: readonly string[] };

const MAX_PROBLEMS = 3;

/** The Details tab of the path panel: what the list row knows at once, then what the detail request adds. */
export function PathDetails(props: {
  analysisId: number;
  path: PathRef;
  row: Path | undefined;
  summary: AnalysisSummary;
  levels: Levels | undefined;
  environment: string;
  url: Url;
  heading: Ref<HTMLHeadingElement>;
}) {
  const { analysisId, path, row, summary, levels, environment, url, heading } = props;
  const detail = useQuery(pathDetailQuery(analysisId, path));
  const sources = useQuery({ ...sourcesQuery(environment), staleTime: Infinity, retryOnMount: false });
  const error = useLoadError(detail);
  const retry = useRetryFailed([detail]);

  const endpoints = endpointIndex(summary);
  const data = detail.data;
  const shown: Shown = {
    key: data?.key ?? row?.key ?? keyOf(path),
    verdict: data?.verdict ?? row?.verdict,
    reasons: data ? (data.reasons ?? []) : (row?.reasons ?? []),
  };
  const { key } = shown;
  const ends = endNames(key, endpoints);
  const title = (
    <h2 ref={heading} tabIndex={-1} className="paths-heading">
      {`${ends.source} → ${ends.destination}`}
    </h2>
  );

  const code = problemCode(error);
  if (code === "path-not-found") {
    return (
      <>
        {title}
        <p>This path is not in the current analysis. The link may be from an older analysis, or the port range changed.</p>
        <Link to={url.listTo({ source: path.source, destination: path.destination, ports: path.ports })}>
          {`Show paths from ${ends.source} to ${ends.destination} on ${path.ports}`}
        </Link>
      </>
    );
  }
  if (code === "analysis-not-found") {
    return (
      <>
        {title}
        <p>This analysis is no longer available.</p>
      </>
    );
  }
  const missing = (["source", "destination"] as const).filter((end) => !endpoints.has(key[end]));
  if (code === "endpoint-not-found" && missing.length > 0) {
    return (
      <>
        {title}
        {missing.map((end) => (
          <div key={end} className="paths-missing">
            <p>{`${key[end]} is not in the current analysis.`}</p>
            <Link to={environmentPath(environment)}>See what was read on Overview</Link>
          </div>
        ))}
      </>
    );
  }

  const answer = shown.verdict ? answerOf(key, shown.verdict, ends, splitEnd(key, endpoints), data) : undefined;
  const ports = path.ports;
  return (
    <>
      {title}
      <EndsBlock pathKey={key} ends={ends} endpoints={endpoints} url={url} environment={environment} />
      <details className="paths-keys">
        <summary>Keys</summary>
        <dl className="paths-terms paths-mono">
          <dt className="ui-muted">Source</dt>
          <dd>{key.source}</dd>
          <dt className="ui-muted">Destination</dt>
          <dd>{key.destination}</dd>
          <dt className="ui-muted">Ports</dt>
          <dd>{ports}</dd>
        </dl>
      </details>
      {shown.verdict && (
        <div className={`paths-answer paths-answer-${shown.verdict}`}>
          <div className="paths-answer-head">
            <strong>
              <VerdictMark verdict={shown.verdict} />
            </strong>
            <span className="paths-mono">{ports}</span>
          </div>
          {answer && <p>{answer.text}</p>}
          {answer?.note && <p className="ui-muted">{answer.note}</p>}
        </div>
      )}
      {shown.reasons.length > 0 && (
        <Reasons
          codes={orderByLevel(levels, shown.reasons)}
          summary={summary}
          sources={sources.data?.items}
          endpoints={endpoints}
          shown={shown}
          environment={environment}
        />
      )}
      <section className="paths-section">
        <h3>Gate chain</h3>
        <ChainArea
          data={data}
          error={error}
          code={code}
          rowVerdict={row !== undefined}
          retry={retry}
          ends={ends}
          split={splitEnd(key, endpoints)}
          explained={new Set(shown.reasons)}
          summary={summary}
          sources={sources.data?.items}
        />
      </section>
      <Assumptions profile={summary.profile} />
      <details className="paths-fold-section">
        <summary>Not examined</summary>
        <p className="ui-muted">Parts of the network Suiro did not check; they could still block this path.</p>
        <UnexaminedList values={summary.unexamined} />
      </details>
    </>
  );
}

function EndsBlock(props: {
  pathKey: PathKey;
  ends: Ends;
  endpoints: ReadonlyMap<string, Endpoint>;
  url: Url;
  environment: string;
}) {
  const { pathKey: key, ends, endpoints, url, environment } = props;
  const describe = (endKey: string) => {
    const e = endpoints.get(endKey);
    if (!e) return "hidden endpoint";
    const qualifier = endpointQualifier(e);
    return [qualifier, e.kind === "workload" && e.source ? `declared in ${sourceName(e.source, environment)}` : undefined].filter(Boolean).join(" · ");
  };
  return (
    <div className="paths-ends">
      <dl className="paths-terms">
        <dt className="ui-muted">Source</dt>
        <dd>{describe(key.source)}</dd>
        <dt className="ui-muted">Destination</dt>
        <dd>{describe(key.destination)}</dd>
      </dl>
      <div className="paths-ends-links">
        <Link to={url.listTo({ source: key.source })}>{`Paths from ${ends.source}`}</Link>
        <Link to={url.listTo({ destination: key.destination })}>{`Paths to ${ends.destination}`}</Link>
      </div>
    </div>
  );
}

function Reasons(props: {
  codes: string[];
  summary: AnalysisSummary;
  sources: readonly RegisteredSource[] | undefined;
  endpoints: ReadonlyMap<string, Endpoint>;
  shown: Shown;
  environment: string;
}) {
  const { codes, summary, sources, endpoints, shown, environment } = props;
  const ends = new Set(
    [shown.key.source, shown.key.destination].flatMap((k) => [k, endpoints.get(k)?.object ?? k]),
  );
  const problemsOf = (code: string): AnalysisProblem[] => {
    const all = summary.problems.filter((p) => p.reason === code);
    const own = all.filter((p) => ends.has(p.subject));
    return own.length > 0 ? own : all;
  };
  const listed = codes.some((c) => problemsOf(c).length > 0);
  return (
    <section className="paths-section">
      <h3>Reasons</h3>
      {codes.map((code) => {
        const info = reasonLabel(code);
        const problems = problemsOf(code);
        const [only] = problems;
        const text = problems.length === 1 && only ? advice(explainProblem(only, sources?.find((s) => s.id === only.subject), "elsewhere", environment)) : advice(info);
        return (
          <div key={code} className="paths-reason">
            <strong>{info.label}</strong>
            {info.title && <p>{info.title}</p>}
            {text && <p className="ui-muted">{text}</p>}
            {problems.length > 0 && (
              <>
                <p className="ui-muted">Reported in this analysis:</p>
                <Fold max={MAX_PROBLEMS}>
                  {problems.map((p, i) => (
                    <div key={i} className="paths-problem-line">
                      <span className="paths-mono">{sourceName(p.subject, environment)}</span>
                      <Place origin={p.origin} summary={summary} sources={sources} />
                      {p.message && <span className="ui-muted">{p.message}</span>}
                    </div>
                  ))}
                </Fold>
              </>
            )}
          </div>
        );
      })}
      {listed && <Link to={environmentPath(environment)}>See what was read on Overview</Link>}
    </section>
  );
}

/** The gate chain's placeholder while what it is drawn from loads. */
export function ChainSkeleton() {
  return (
    <div className="paths-chain-skeleton" aria-hidden="true">
      <span className="ui-skel" />
      <span className="ui-skel" />
      <span className="ui-skel" />
    </div>
  );
}

function ChainArea(props: {
  data: PathDetail | undefined;
  error: unknown;
  code: string | undefined;
  rowVerdict: boolean;
  retry: () => void;
  ends: Ends;
  split: "source" | "destination" | undefined;
  explained: ReadonlySet<string>;
  summary: AnalysisSummary;
  sources: readonly RegisteredSource[] | undefined;
}) {
  const { data, error, code, rowVerdict, retry, ends, split, explained, summary, sources } = props;
  if (data) {
    return <GateChain detail={data} ends={ends} split={split} explained={explained} summary={summary} sources={sources} />;
  }
  if (error === undefined) return <ChainSkeleton />;
  if (code === "explain-unavailable") {
    return (
      <p>{`The gate chain can no longer be computed for this analysis.${rowVerdict ? " The verdict still holds." : ""}`}</p>
    );
  }
  const title = code === "explain-timeout" ? "Computing the gate chain took too long." : "Could not load the gate chain.";
  return <LoadError title={title} error={error} onRetry={retry} />;
}

const SETTINGS: { field: "cni" | "networkPolicyEnforcement" | "ipBlockAppliesToPods" | "podCIDRs"; label: string }[] = [
  { field: "cni", label: "CNI" },
  { field: "networkPolicyEnforcement", label: "NetworkPolicy enforcement" },
  { field: "ipBlockAppliesToPods", label: "ipBlock applies to pods" },
  { field: "podCIDRs", label: "Pod CIDRs" },
];

function Assumptions({ profile }: { profile: ClusterProfile }) {
  return (
    <details className="paths-fold-section">
      <summary>Assumptions</summary>
      <p className="ui-muted">What Suiro assumed about the cluster for this path.</p>
      <dl className="paths-terms">
        {SETTINGS.map(({ field, label }) => {
          const value = profile[field];
          const text = Array.isArray(value) ? value.join(", ") : value;
          const from = profile.sources?.[field];
          return (
            <Fragment key={field}>
              <dt className="ui-muted">{label}</dt>
              <dd>
                {text || "Unknown"}
                {from && <span className="ui-muted">{from === "admin" ? " · set by admin" : ` · from ${from}`}</span>}
              </dd>
            </Fragment>
          );
        })}
      </dl>
    </details>
  );
}
