import { useInfiniteQuery, useQuery, type InfiniteData, type UseInfiniteQueryResult } from "@tanstack/react-query";
import { useEffect, useRef, type ReactNode } from "react";
import { Link, useOutletContext } from "react-router";
import { problemCode, problemDetail } from "../../api/errors";
import { analysisQuery, pathsQuery, reasonsQuery, sourcesQuery } from "../../api/queries";
import type { AnalysisSummary, Endpoint, Path, PathList } from "../../api/types";
import { FailedStrip, NoWorkloadsLine, PartialCauses, PartialStrip, Strip } from "../../components/analysis-strips";
import { LoadError } from "../../components/load-error";
import { PageTitle } from "../../components/page-title";
import { endpointIndex, endpointName, workloadNamespaces } from "../../lib/endpoints";
import { pathRefText } from "../../lib/open-path";
import { exactCounts, footerLine } from "../../lib/path-counts";
import { ignoredNote, pathsRequest, type PathsRequest } from "../../lib/path-filter";
import { isPartialCause, noWorkloadSources } from "../../lib/reasons";
import { classify } from "../../lib/status";
import { formatWhen } from "../../lib/time";
import { useLoadError } from "../../lib/use-load-error";
import { useNow } from "../../lib/use-now";
import { usePageNotice } from "../../lib/use-page-notice";
import { useRetryFailed } from "../../lib/use-retry-failed";
import { environmentPath } from "../../shell/navigation";
import type { ShellContext } from "../../shell/environment-shell";
import { CountRow } from "./count-row";
import { Filters } from "./filters";
import { pathKeyText } from "./model";
import { PathDetails } from "./path-details";
import { PathInfo } from "./path-info";
import { PathPanel } from "./path-panel";
import { PathsTable, TableSkeleton } from "./paths-table";
import { usePanelFocus } from "./use-panel-focus";
import { usePathsUrl } from "./use-paths-url";
import { useTakingLong } from "./use-taking-long";
import "./paths.css";

const NOT_AVAILABLE = "analysis-not-found";

export function PathsPage() {
  const { name, env, list } = useOutletContext<ShellContext>();
  const url = usePathsUrl();
  const status = env && classify(env);
  const baselineRef = status && "baseline" in status ? status.baseline : undefined;

  const summary = useQuery({ ...analysisQuery(baselineRef?.id ?? 0), enabled: baselineRef !== undefined });
  const data = baselineRef && summary.data;
  const request = data && data.edges.length > 0 ? pathsRequest(url.filter, data) : undefined;
  const paths = useInfiniteQuery({
    ...pathsQuery(baselineRef?.id ?? 0, request?.query ?? {}),
    enabled: request !== undefined,
  });
  const rows = paths.data?.pages.flatMap((p) => p.items) ?? [];
  const reasons = useQuery(reasonsQuery());
  // Only the causes of an analysis with no paths say anything about its sources.
  const unexplained =
    data !== undefined &&
    request === undefined &&
    !data.endpoints.some((e) => e.kind === "workload") &&
    data.problems.some((p) => isPartialCause(reasons.data, p.reason));
  const sources = useQuery({ ...sourcesQuery(name), enabled: unexplained });

  const listError = useLoadError(list);
  const summaryError = useLoadError(summary);
  const pathsError = useLoadError(paths);
  // A failed later page has its own Retry beside the rows.
  const retry = useRetryFailed(paths.data ? [list, summary] : [list, summary, paths]);
  const now = useNow(list.dataUpdatedAt);
  const notice = usePageNotice([list], env ? (baselineRef ?? null) : undefined, now);

  const loading = env
    ? baselineRef !== undefined &&
      (data
        ? request !== undefined && !paths.data && pathsError === undefined
        : summaryError === undefined)
    : listError === undefined;
  const takingLong = useTakingLong(loading);

  const skeleton = (
    <div className="ui-card">
      <TableSkeleton />
      {takingLong && <TakingLong />}
    </div>
  );
  const failedLink = <Link to={environmentPath(name)}>See causes on Overview</Link>;

  let body: ReactNode;
  if (!status) {
    body = listError !== undefined ? <CouldNotLoad error={listError} onRetry={retry} /> : skeleton;
  } else if (status.kind === "reading") {
    body = <div className="ui-card paths-card">Paths appear after the first analysis.</div>;
  } else if (status.kind === "failed-first") {
    body = (
      <FailedStrip status={status} now={now}>
        {failedLink}
      </FailedStrip>
    );
  } else {
    let result: ReactNode;
    if (problemCode(summaryError) === NOT_AVAILABLE) result = <Unavailable />;
    else if (summaryError !== undefined) result = <CouldNotLoad error={summaryError} onRetry={retry} />;
    else if (!data) result = skeleton;
    else if (!request) {
      const empty = noWorkloadSources(data, reasons.data);
      let line: ReactNode = "This analysis has no paths.";
      if (empty) line = <NoWorkloadsLine ids={empty} />;
      else if (unexplained) {
        line = (
          <PartialCauses
            problems={data.problems}
            levels={reasons.data}
            sources={sources.data?.items}
            where="elsewhere"
          />
        );
      }
      result = (
        <div className="ui-card paths-card">
          <strong>No paths</strong>
          <div className="ui-stack">{line}</div>
        </div>
      );
    } else {
      result = (
        <Results
          data={data}
          request={request}
          paths={paths}
          rows={rows}
          error={pathsError}
          retry={retry}
          takingLong={takingLong}
        />
      );
    }
    body = (
      <>
        {status.kind === "failed-older" && (
          <FailedStrip status={status} data={data} now={now}>
            {failedLink}
          </FailedStrip>
        )}
        {status.baseline.status === "partial" && <PartialStrip>{failedLink}</PartialStrip>}
        {data && !["on", "off"].includes(data.profile.networkPolicyEnforcement ?? "") && (
          <Strip tone="unknown">
            <span>
              NetworkPolicy enforcement is unknown for this cluster. Where a policy would block a path, the path shows
              as unknown. Ask your Suiro admin to set networkPolicyEnforcement in the cluster profile.
            </span>
            <Link to={url.to({ verdict: ["unknown"] })}>Show unknown paths</Link>
          </Strip>
        )}
        {result}
      </>
    );
  }

  const pathText = url.path ? pathRefText(url.path) : undefined;
  const heading = usePanelFocus(pathText ?? (url.info ? "info" : undefined));
  const row = pathText === undefined ? undefined : rows.find((r) => pathKeyText(r.key) === pathText);
  let panel: ReactNode = null;
  if (url.info) {
    panel = (
      <PathPanel url={url} tabs={url.path !== undefined}>
        <PathInfo heading={heading} />
      </PathPanel>
    );
  } else if (url.path && baselineRef && summaryError === undefined) {
    panel = (
      <PathPanel url={url} tabs>
        {data ? (
          <PathDetails
            analysisId={baselineRef.id}
            path={url.path}
            row={row}
            summary={data}
            levels={reasons.data}
            environment={name}
            url={url}
            heading={heading}
          />
        ) : (
          <div className="paths-chain-skeleton" aria-hidden="true">
            <span className="ui-skel" />
            <span className="ui-skel" />
            <span className="ui-skel" />
          </div>
        )}
      </PathPanel>
    );
  }

  return (
    <div
      className={panel ? "paths paths-open" : "paths"}
      onKeyDown={(e) => {
        if (e.key === "Escape" && !e.defaultPrevented && panel) url.close();
      }}
    >
      <PageTitle
        title="Paths"
        meta={
          baselineRef && (
            <>
              {`from ${formatWhen(baselineRef.createdAt, now)} `}
              <Link to={url.infoTo(true)} data-path="info">
                Info
              </Link>
            </>
          )
        }
        notice={notice}
      />
      <div className="paths-list">{body}</div>
      {panel}
    </div>
  );
}

function TakingLong() {
  return (
    <p className="paths-long ui-muted" role="status">
      This is taking longer than usual.
    </p>
  );
}

function CouldNotLoad({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  return <LoadError title="Could not load this analysis." error={error} onRetry={onRetry} />;
}

function Unavailable() {
  return <div className="ui-card paths-card">This analysis is no longer available.</div>;
}

const ENDPOINT_KEYS = ["endpoint", "source", "destination"] as const;

/** Everything below the strips once there is something to ask for: problem lines, the count and the table. */
function Results(props: {
  data: AnalysisSummary;
  request: PathsRequest;
  paths: UseInfiniteQueryResult<InfiniteData<PathList>>;
  rows: Path[];
  error: unknown;
  retry: () => void;
  takingLong: boolean;
}) {
  const { data, request, paths, rows, error, retry, takingLong } = props;
  const { name } = useOutletContext<ShellContext>();
  const url = usePathsUrl();
  const { filter } = url;
  const index: ReadonlyMap<string, Endpoint> = endpointIndex(data);
  const more = paths.hasNextPage;
  const exact = exactCounts(data.edges, index, request.scoped);
  const code = problemCode(error);
  const unknownEnds =
    code === "endpoint-not-found"
      ? ENDPOINT_KEYS.flatMap((key) => {
          const value = request.scoped[key];
          return value !== undefined && !index.has(value) ? [{ key, value }] : [];
        })
      : [];
  const empty = paths.data !== undefined && rows.length === 0 && !more;

  // "Load more" leaves with the last page; the focus it held goes to the count line.
  const countRef = useRef<HTMLParagraphElement>(null);
  const asked = JSON.stringify(request.query);
  const loadedMore = useRef<string>(undefined);
  useEffect(() => {
    if (loadedMore.current !== asked || more) return;
    loadedMore.current = undefined;
    if (document.activeElement === document.body) countRef.current?.focus();
  }, [asked, more]);

  function loadMore() {
    loadedMore.current = asked;
    void paths.fetchNextPage({ cancelRefetch: false });
  }

  const clear = url.hasFilterKeys && (
    <button type="button" className="ui-button" onClick={url.clear}>
      Clear filters
    </button>
  );

  let table: ReactNode;
  if (code === NOT_AVAILABLE) table = <Unavailable />;
  else if (error !== undefined && code === "invalid-parameter") {
    table = (
      <div className="ui-card paths-card">
        <span>{`The server did not accept a filter: ${problemDetail(error) ?? ""}`}</span>
        {clear}
      </div>
    );
  } else if (unknownEnds.length > 0) table = null;
  else if (error !== undefined) table = <LoadError title="Could not load paths." error={error} onRetry={retry} />;
  else if (!paths.data) {
    table = (
      <div className="ui-card">
        <TableSkeleton />
        {takingLong && <TakingLong />}
      </div>
    );
  } else if (empty && filter.source !== undefined && filter.destination !== undefined) {
    const ends = `from ${endpointName(filter.source, index.get(filter.source))} to ${endpointName(filter.destination, index.get(filter.destination))}`;
    table = (
      <div className="ui-card paths-card">
        {filter.verdict.length > 0 ? (
          <>
            <span>{`No path ${ends} matches the verdict filter.`}</span>
            <button type="button" className="ui-button" onClick={() => url.set({ verdict: [] })}>
              Show every verdict
            </button>
          </>
        ) : (
          <span>{`Suiro computes no paths ${ends}.`}</span>
        )}
      </div>
    );
  } else if (empty) {
    table = (
      <div className="ui-card paths-card">
        <span>No paths match these filters.</span>
        {clear}
      </div>
    );
  } else {
    table = (
      <div className="ui-card">
        <PathsTable rows={rows} endpoints={index} open={url.path} />
        {more && (
          <div className="paths-footer">
            <span className="ui-muted">{footerLine(exact, filter.verdict, rows.length)}</span>
            {paths.isFetchNextPageError && !paths.isFetchingNextPage && (
              <span role="alert">Could not load more paths.</span>
            )}
            {/* One button for all three, so the focus stays on it. */}
            <button type="button" className="ui-button" onClick={loadMore}>
              {paths.isFetchingNextPage ? "Loading…" : paths.isFetchNextPageError ? "Retry" : "Load more"}
            </button>
          </div>
        )}
      </div>
    );
  }

  const counted = code !== NOT_AVAILABLE && unknownEnds.length === 0 && !empty && (exact || rows.length > 0);
  return (
    <>
      <Filters
        url={url}
        environment={name}
        namespaces={workloadNamespaces(data)}
        endpoints={index}
        unknown={new Set(unknownEnds.map((e) => e.key))}
      />
      {url.ignored.length > 0 && <p className="paths-note ui-muted">{ignoredNote(url.ignored)}</p>}
      {request.missingNamespaces.map(({ key, value }) => (
        <div key={`${key}=${value}`} className="paths-problem">
          <span>{`${value} is not in this analysis.`}</span>
          <button
            type="button"
            className="ui-button"
            onClick={() => url.set({ [key]: filter[key].filter((v) => v !== value) })}
          >
            Remove filter
          </button>
        </div>
      ))}
      {unknownEnds.map(({ key, value }) => (
        <div key={key} className="paths-problem">
          <span>{`${value} is not in this analysis.`}</span>
          <button type="button" className="ui-button" onClick={() => url.set({ [key]: undefined })}>
            Remove filter
          </button>
          <span>
            Not listed? <Link to={environmentPath(name)}>See what was read on Overview</Link>
          </span>
        </div>
      ))}
      {counted && (
        <CountRow
          exact={exact}
          verdicts={filter.verdict}
          loaded={rows.length}
          more={more}
          to={url.to}
          lineRef={countRef}
        />
      )}
      {table}
    </>
  );
}
