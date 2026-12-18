import { lazy, Suspense, useRef, type ReactNode } from "react";
import { Link } from "react-router";
import type { AnalysisSummary, Verdict } from "../../../api/types";
import { VerdictIcon } from "../../../components/icons";
import { endpointIndex } from "../../../lib/endpoints";
import { pairText } from "../../../lib/open-path";
import { hasScope, type PathsRequest } from "../../../lib/path-filter";
import { formatCount } from "../../../lib/status";
import { VERDICTS } from "../../../lib/verdict";
import { unknownEndsOf } from "../unknown-ends";
import { PathsError, TakingLong } from "../paths-error";
import type { usePathsUrl } from "../use-paths-url";
import { useTakingLong } from "../use-taking-long";
import {
  draw,
  namespaceGraph,
  REACH_LABEL,
  REACH_VERDICT,
  REACHES,
  workloadGraph,
  type MapGraph,
  type Reach,
} from "./graph";
import { MAX_MAP_PATHS, mapQuery, type useMapPaths } from "./use-map-paths";
import "./map.css";

const MapCanvas = lazy(() => import("./map-canvas"));

const MAX_NODES = 150;

const REACH_MEANING: Record<Reach, string> = {
  open: "Every path of the pair is allowed.",
  partly: "Some paths are allowed, or only from some addresses.",
  unknown: "No path is known to be allowed, and at least one could not be decided.",
  blocked: "Every path is denied.",
};

type Url = ReturnType<typeof usePathsUrl>;

const plural = (n: number, one: string, many: string) => `${formatCount(n)} ${n === 1 ? one : many}`;

/**
 * The map view below the filters: of namespaces without a scope, else of the workloads of `paths`. `verdicts`
 * are the ones the map shows, chosen or default; `total` is the number of paths of the scope, when known.
 */
export function MapView(props: {
  url: Url;
  analysisId: number;
  data: AnalysisSummary;
  request: PathsRequest;
  verdicts: readonly Verdict[];
  paths: ReturnType<typeof useMapPaths>;
  total: number | undefined;
}) {
  const { url, analysisId, data, request, verdicts, paths, total } = props;
  const section = useRef<HTMLElement>(null);
  const workload = hasScope(request.scoped);
  const tooMany = paths.tooMany || (total ?? 0) > MAX_MAP_PATHS;
  const loading = workload && !tooMany && paths.error === undefined && !paths.paths;
  const takingLong = useTakingLong(loading);
  const pair = url.path ?? url.pair;
  const open = workload && pair ? pairText(pair) : undefined;
  const index = endpointIndex(data);

  // A graph to draw, or what stands in place of one.
  let graph: MapGraph | undefined;
  let content: ReactNode = null;
  if (!workload) {
    graph = namespaceGraph(data);
  } else if (paths.error !== undefined) {
    // An unknown endpoint key is said under the filters.
    if (unknownEndsOf(paths.error, request, index).length === 0) {
      content = (
        <PathsError error={paths.error} title="Could not load all paths for the map." url={url} onRetry={paths.retry} />
      );
    }
  } else if (tooMany) {
    const count =
      total === undefined ? `more than ${formatCount(MAX_MAP_PATHS)} paths` : `${formatCount(total)} paths`;
    content = tooLarge(url, count);
  } else if (!paths.paths) {
    const of = total === undefined ? "" : ` of ${formatCount(total)}`;
    content = (
      <div className="ui-card paths-card">
        <span>{`Loading paths… ${formatCount(paths.loaded)}${of}`}</span>
        {takingLong && <TakingLong />}
      </div>
    );
  } else {
    graph = workloadGraph(paths.paths, index);
  }
  const drawn =
    graph &&
    drawnOf({
      url,
      graph,
      verdicts,
      analysisId,
      query: workload ? mapQuery(request.query) : request.query,
      open,
      scoped: workload,
    });

  return (
    <section
      className="map"
      ref={section}
      tabIndex={-1}
      aria-label={drawn?.label ?? "Map"}
      onClickCapture={(e) => {
        // The link may leave with the redraw it causes; the focus stays in the map.
        if ((e.target as Element).closest("a")) section.current?.focus({ preventScroll: true });
      }}
    >
      {workload && (
        <p className="map-line-note">
          <Link to={url.scopeTo({})}>← All namespaces</Link>
        </p>
      )}
      {!workload && request.scoped.ports !== undefined && (
        <p className="map-line-note">
          The port filter is not applied here: arrows between namespaces carry no ports. Open a namespace to use it.
        </p>
      )}
      {content}
      {drawn?.content}
    </section>
  );
}

function tooLarge(url: Url, what: string): ReactNode {
  return (
    <div className="ui-card paths-card">
      <span>{`This view has ${what}, too many to draw. Narrow it with the filters above, or use the list.`}</span>
      <Link to={url.viewTo(false)}>Show as list</Link>
    </div>
  );
}

/** A graph under the chosen verdicts: the canvas with its lines and legend, or the card that stands for it. */
function drawnOf(props: {
  url: Url;
  graph: MapGraph;
  verdicts: readonly Verdict[];
  analysisId: number;
  query: unknown;
  open: string | undefined;
  scoped: boolean;
}): { label: string; content: ReactNode } {
  const { url, graph, verdicts, analysisId, query, open, scoped } = props;
  const plain = draw(graph, verdicts);
  const drawing = open === undefined ? plain : draw(graph, verdicts, open);
  // A different layout only when the open pair adds an arrow, so opening a drawn pair does not redraw.
  const extra = drawing.arrows.length > plain.arrows.length;
  const layoutKey = JSON.stringify([analysisId, query, verdicts, ...(extra ? [open] : [])]);
  const chosen = url.filter.verdict.length > 0;
  const everyPair = url.to({ verdict: [...VERDICTS] });

  const card = (text: string, action: ReactNode) => ({
    label: "Map",
    content: (
      <div className="ui-card paths-card">
        <span>{text}</span>
        {action}
      </div>
    ),
  });
  if (graph.arrows.length === 0) {
    return card(
      "No paths match these filters.",
      url.hasFilterKeys && (
        <button type="button" className="ui-button" onClick={url.clear}>
          Clear filters
        </button>
      ),
    );
  }
  if (drawing.arrows.length === 0) {
    return chosen
      ? card("No path in this view has the chosen verdicts.", <Link to={everyPair}>Show every pair</Link>)
      : card("Every path in this view is blocked.", <Link to={everyPair}>Show blocked pairs</Link>);
  }
  if (drawing.nodes.length > MAX_NODES) {
    const what = scoped ? "workloads and networks" : "namespaces and networks";
    return { label: "Map", content: tooLarge(url, `${formatCount(drawing.nodes.length)} ${what}`) };
  }

  const out = drawing.filteredOut;
  const noted = drawing.arrows.filter((a) => !a.atRest).length;
  const atRest = drawing.arrows.length - noted;
  return {
    label: `${plural(drawing.nodes.length, "box", "boxes")}, ${plural(atRest, "arrow", "arrows")} drawn; the list view has the same paths.`,
    content: (
      <>
        {out > 0 && (
          <p className="map-line-note">
            {chosen
              ? `${plural(out, "pair without the chosen verdicts is", "pairs without the chosen verdicts are")} not drawn. `
              : `${plural(out, "blocked pair is", "blocked pairs are")} not drawn. `}
            <Link to={everyPair}>{chosen ? "Show every pair" : "Show them"}</Link>
          </p>
        )}
        {noted > 0 && (
          <p className="map-line-note">
            {`${plural(noted, "more connection is", "more connections are")} written on the boxes. Point at a box, or tab to it, to see its arrows.`}
          </p>
        )}
        <Suspense fallback={<div className="ui-card map-waiting">Drawing the map…</div>}>
          <MapCanvas key={layoutKey} layoutKey={layoutKey} drawing={drawing} scoped={scoped} open={open} />
        </Suspense>
        <Legend />
        <p className="map-line-note map-rules ui-muted">Arrows are rules, not observed traffic.</p>
        {drawing.unconnected.length > 0 && (
          <p className="map-line-note ui-muted">{`Not connected in this view: ${drawing.unconnected.join(", ")}`}</p>
        )}
      </>
    ),
  };
}

function Legend() {
  return (
    <ul className="map-legend">
      {REACHES.map((reach) => (
        <li key={reach} title={REACH_MEANING[reach]}>
          <svg className={`map-sample map-arrow-${reach}`} width="28" height="8" aria-hidden="true">
            <path className="map-line" d="M 0 4 H 28" />
          </svg>
          <VerdictIcon verdict={REACH_VERDICT[reach]} />
          <span>{REACH_LABEL[reach]}</span>
        </li>
      ))}
    </ul>
  );
}
