import type { ReactNode } from "react";
import { Link } from "react-router";
import { problemCode } from "../../api/errors";
import type { AnalysisSummary, Endpoint } from "../../api/types";
import { endpointIndex, workloadNamespaces } from "../../lib/endpoints";
import { ENDPOINT_KEYS, ignoredNote, type PathsRequest } from "../../lib/path-filter";
import { environmentPath } from "../../shell/navigation";
import { Filters } from "./filters";
import type { usePathsUrl } from "./use-paths-url";

/** The endpoint filters the server rejected the request for, because the analysis does not have their key. */
export function unknownEndsOf(error: unknown, request: PathsRequest, index: ReadonlyMap<string, Endpoint>) {
  if (problemCode(error) !== "endpoint-not-found") return [];
  return ENDPOINT_KEYS.flatMap((key) => {
    const value = request.scoped[key];
    return value !== undefined && !index.has(value) ? [{ key, value }] : [];
  });
}

/** What both views of the page share: the filters and the lines about what they could not apply. */
export function FilterFrame(props: {
  url: ReturnType<typeof usePathsUrl>;
  environment: string;
  data: AnalysisSummary;
  request: PathsRequest;
  error: unknown;
  children: ReactNode;
}) {
  const { url, environment, data, request, error, children } = props;
  const index: ReadonlyMap<string, Endpoint> = endpointIndex(data);
  const unknownEnds = unknownEndsOf(error, request, index);
  return (
    <>
      <Filters
        url={url}
        environment={environment}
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
            onClick={() => url.set({ [key]: url.filter[key].filter((v) => v !== value) })}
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
            Not listed? <Link to={environmentPath(environment)}>See what was read on Overview</Link>
          </span>
        </div>
      ))}
      {children}
    </>
  );
}
