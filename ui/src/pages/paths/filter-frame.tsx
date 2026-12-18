import type { ReactNode } from "react";
import { Link } from "react-router";
import { problemCode } from "../../api/errors";
import type { AnalysisSummary, Endpoint, Verdict } from "../../api/types";
import { endpointIndex, workloadNamespaces } from "../../lib/endpoints";
import { ENDPOINT_KEYS, ignoredNote, type PathsRequest } from "../../lib/path-filter";
import { environmentPath } from "../../shell/navigation";
import { Filters } from "./filters";
import { useNarrow } from "./use-media-query";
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
  verdicts?: readonly Verdict[] | undefined;
  children: ReactNode;
}) {
  const { url, environment, data, request, error, verdicts, children } = props;
  const narrow = useNarrow();
  const index: ReadonlyMap<string, Endpoint> = endpointIndex(data);
  const unknownEnds = unknownEndsOf(error, request, index);
  return (
    <>
      {!narrow && (
        <nav className="map-switch" aria-label="View">
          {[false, true].map((map) => (
            <Link
              key={String(map)}
              to={url.viewTo(map)}
              className="paths-tab"
              {...(url.map === map && { "aria-current": "true" as const })}
            >
              {map ? "Map" : "List"}
            </Link>
          ))}
        </nav>
      )}
      <Filters
        verdicts={verdicts}
        url={url}
        environment={environment}
        namespaces={workloadNamespaces(data)}
        endpoints={index}
        unknown={new Set(unknownEnds.map((e) => e.key))}
      />
      {narrow && url.map && <p className="paths-note ui-muted">The map needs a wider window.</p>}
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
