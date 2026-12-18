import { lazy, Suspense, useRef, type ReactNode } from "react";
import { Link } from "react-router";
import type { AnalysisSummary, Verdict } from "../../../api/types";
import { VerdictIcon } from "../../../components/icons";
import { hasScope, type PathsRequest } from "../../../lib/path-filter";
import { formatCount } from "../../../lib/status";
import { VERDICTS } from "../../../lib/verdict";
import type { usePathsUrl } from "../use-paths-url";
import { draw, namespaceGraph, REACH_LABEL, REACH_VERDICT, REACHES, type MapGraph, type Reach } from "./graph";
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

/** The map view below the filters. `verdicts` are the ones the map shows, chosen or default. */
export function MapView(props: {
  url: Url;
  analysisId: number;
  data: AnalysisSummary;
  request: PathsRequest;
  verdicts: readonly Verdict[];
}) {
  const { url, analysisId, data, request, verdicts } = props;
  const section = useRef<HTMLElement>(null);
  const workload = hasScope(request.scoped);
  const layoutKey = JSON.stringify([analysisId, request.query, verdicts]);

  let label = "Map";
  let content: ReactNode;
  if (workload) {
    content = <div className="ui-card paths-card">Open the list to see these paths.</div>;
  } else {
    const graph = namespaceGraph(data);
    const shown = drawnOf({ url, graph, verdicts, layoutKey, scoped: workload });
    label = shown.label;
    content = (
      <>
        {request.scoped.ports !== undefined && (
          <p className="map-line-note">
            The port filter is not applied here: arrows between namespaces carry no ports. Open a namespace to use it.
          </p>
        )}
        {shown.content}
      </>
    );
  }

  return (
    <section
      className="map"
      ref={section}
      tabIndex={-1}
      aria-label={label}
      onClickCapture={(e) => {
        // The link may leave with the redraw it causes; the focus stays in the map.
        if ((e.target as Element).closest("a")) section.current?.focus({ preventScroll: true });
      }}
    >
      {content}
    </section>
  );
}

/** A graph under the chosen verdicts: the canvas with its lines and legend, or the card that stands for it. */
function drawnOf(props: {
  url: Url;
  graph: MapGraph;
  verdicts: readonly Verdict[];
  layoutKey: string;
  scoped: boolean;
}): { label: string; content: ReactNode } {
  const { url, graph, verdicts, layoutKey, scoped } = props;
  const drawing = draw(graph, verdicts);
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
    return card(
      `This view has ${formatCount(drawing.nodes.length)} ${what}, too many to draw. Narrow it with the filters above, or use the list.`,
      <Link to={url.viewTo(false)}>Show as list</Link>,
    );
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
          <MapCanvas key={layoutKey} layoutKey={layoutKey} drawing={drawing} scoped={scoped} />
        </Suspense>
        <Legend />
        <p className="map-line-note ui-muted">Arrows are rules, not observed traffic.</p>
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
