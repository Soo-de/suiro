import type { InfiniteData, UseInfiniteQueryResult } from "@tanstack/react-query";
import { useEffect, useRef, type ReactNode } from "react";
import { problemCode } from "../../api/errors";
import type { AnalysisSummary, Endpoint, Path, PathList } from "../../api/types";
import { endpointIndex, endpointName } from "../../lib/endpoints";
import { exactCounts, footerLine } from "../../lib/path-counts";
import type { PathsRequest } from "../../lib/path-filter";
import { CountRow } from "./count-row";
import { unknownEndsOf } from "./filter-frame";
import { PathsError, TakingLong } from "./paths-error";
import { PathsTable, TableSkeleton } from "./paths-table";
import type { usePathsUrl } from "./use-paths-url";

/** The list view below the filters: the count and the table. */
export function ListResults(props: {
  url: ReturnType<typeof usePathsUrl>;
  data: AnalysisSummary;
  request: PathsRequest;
  paths: UseInfiniteQueryResult<InfiniteData<PathList>>;
  rows: Path[];
  error: unknown;
  retry: () => void;
  takingLong: boolean;
}) {
  const { url, data, request, paths, rows, error, retry, takingLong } = props;
  const { filter } = url;
  const index: ReadonlyMap<string, Endpoint> = endpointIndex(data);
  const more = paths.hasNextPage;
  const exact = exactCounts(data.edges, index, request.scoped);
  const code = problemCode(error);
  const unknownEnds = unknownEndsOf(error, request, index);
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
  if (unknownEnds.length > 0) table = null;
  else if (error !== undefined) {
    table = <PathsError error={error} title="Could not load paths." url={url} onRetry={retry} />;
  } else if (!paths.data) {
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
        <PathsTable rows={rows} endpoints={index} url={url} />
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

  const counted = code !== "analysis-not-found" && unknownEnds.length === 0 && !empty && (exact || rows.length > 0);
  return (
    <>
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
