import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { type ReactNode } from "react";
import { Link, useOutletContext } from "react-router";
import { problemCode } from "../../api/errors";
import { analysisQuery, pathsQuery, reasonsQuery, sourcesQuery } from "../../api/queries";
import { FailedStrip, NoWorkloadsLine, PartialCauses, PartialStrip, Strip } from "../../components/analysis-strips";
import { LoadError } from "../../components/load-error";
import { PageTitle } from "../../components/page-title";
import { endpointIndex } from "../../lib/endpoints";
import { pairText, pathRefText } from "../../lib/open-path";
import { exactCounts } from "../../lib/path-counts";
import { hasScope, pathsRequest } from "../../lib/path-filter";
import { isPartialCause, noWorkloadSources } from "../../lib/reasons";
import { classify, totalOf } from "../../lib/status";
import { VERDICTS } from "../../lib/verdict";
import { formatWhen } from "../../lib/time";
import { useLoadError } from "../../lib/use-load-error";
import { useNow } from "../../lib/use-now";
import { usePageNotice } from "../../lib/use-page-notice";
import { useRetryFailed } from "../../lib/use-retry-failed";
import { environmentPath } from "../../shell/navigation";
import type { ShellContext } from "../../shell/environment-shell";
import { FilterFrame } from "./filter-frame";
import { ListResults } from "./list-results";
import { MapView } from "./map/map-view";
import { PairPanel } from "./map/pair-panel";
import { MAX_MAP_PATHS, useMapPaths } from "./map/use-map-paths";
import { pathKeyText } from "./model";
import { ChainSkeleton, PathDetails } from "./path-details";
import { PathInfo } from "./path-info";
import { PathPanel } from "./path-panel";
import { TakingLong, Unavailable } from "./paths-error";
import { TableSkeleton } from "./paths-table";
import { useNarrow } from "./use-media-query";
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
  const narrow = useNarrow();
  const onMap = url.map && !narrow;
  const paths = useInfiniteQuery({
    ...pathsQuery(baselineRef?.id ?? 0, request?.query ?? {}),
    enabled: request !== undefined && !onMap,
  });
  // The map shows the chosen verdicts, and without a choice every one but Deny.
  const chosen = url.filter.verdict;
  const mapVerdicts = VERDICTS.filter((v) => (chosen.length > 0 ? chosen.includes(v) : v !== "deny"));
  const scopedMap = onMap && request !== undefined && hasScope(request.scoped);
  const mapCounts = scopedMap && data ? exactCounts(data.edges, endpointIndex(data), request.scoped) : undefined;
  const mapTotal = mapCounts && totalOf(mapCounts);
  const mapPaths = useMapPaths(baselineRef?.id ?? 0, request, scopedMap && (mapTotal ?? 0) <= MAX_MAP_PATHS);
  const rows = (onMap ? mapPaths.paths : paths.data?.pages.flatMap((p) => p.items)) ?? [];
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
  const retry = useRetryFailed(paths.data || onMap ? [list, summary] : [list, summary, paths]);
  const now = useNow(list.dataUpdatedAt);
  const notice = usePageNotice([list], env ? (baselineRef ?? null) : undefined, now);

  const loading = env
    ? baselineRef !== undefined &&
      (data
        ? request !== undefined && !onMap && !paths.data && pathsError === undefined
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
            environment={data.environment}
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
        <FilterFrame
          url={url}
          environment={name}
          data={data}
          request={request}
          error={onMap ? mapPaths.error : pathsError}
          verdicts={onMap ? mapVerdicts : undefined}
        >
          {onMap ? (
            <MapView
              url={url}
              analysisId={baselineRef?.id ?? 0}
              data={data}
              request={request}
              verdicts={mapVerdicts}
              paths={mapPaths}
              total={mapTotal}
            />
          ) : (
            <ListResults
              url={url}
              data={data}
              request={request}
              paths={paths}
              rows={rows}
              error={pathsError}
              retry={retry}
              takingLong={takingLong}
            />
          )}
        </FilterFrame>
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
  // A pair is opened on the workload map only.
  const pair = scopedMap ? url.pair : undefined;
  const heading = usePanelFocus(url.info ? "info" : (pathText ?? (pair && pairText(pair))));
  const row = pathText === undefined ? undefined : rows.find((r) => pathKeyText(r.key) === pathText);
  let panel: ReactNode = null;
  if (url.info) {
    panel = (
      <PathPanel url={url} tabs={url.path !== undefined} map={onMap} ports={scopedMap}>
        <PathInfo heading={heading} />
      </PathPanel>
    );
  } else if (url.path && baselineRef && summaryError === undefined) {
    panel = (
      <PathPanel url={url} tabs map={onMap} ports={scopedMap}>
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
          <ChainSkeleton />
        )}
      </PathPanel>
    );
  } else if (pair && data) {
    panel = (
      <PathPanel url={url} tabs={false} map>
        <PairPanel
          url={url}
          pair={pair}
          paths={mapPaths.paths}
          loading={mapPaths.error === undefined && !mapPaths.tooMany && (mapTotal ?? 0) <= MAX_MAP_PATHS}
          endpoints={endpointIndex(data)}
          heading={heading}
        />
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

function CouldNotLoad({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  return <LoadError title="Could not load this analysis." error={error} onRetry={onRetry} />;
}
