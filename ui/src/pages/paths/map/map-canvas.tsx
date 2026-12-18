import { useQuery } from "@tanstack/react-query";
import {
  Controls,
  getViewportForBounds,
  ReactFlow,
  useReactFlow,
  ViewportPortal,
  type Node,
  type NodeProps,
  type NodeTypes,
  type ReactFlowInstance,
  type Viewport,
} from "@xyflow/react";
import "@xyflow/react/dist/base.css";
import { createContext, memo, useCallback, useContext, useMemo, useRef, useState, type FocusEvent } from "react";
import { Link, type To } from "react-router";
import { LoadError } from "../../../components/load-error";
import { VerdictIcon } from "../../../components/icons";
import { formatCount } from "../../../lib/status";
import { VERDICTS } from "../../../lib/verdict";
import { usePathsUrl } from "../use-paths-url";
import { noteText, REACH_LABEL, REACH_VERDICT, type Drawing, type MapNode } from "./graph";
import { arrowShape, layoutDrawing, spreadEnds, type Rect } from "./layout";
import { useFillWindow } from "./use-fill-window";

type DrawnNode = Drawing["nodes"][number];
type DrawnArrow = Drawing["arrows"][number];

const MapContext = createContext<{ scoped: boolean; activate: (id: string) => void }>({
  scoped: false,
  activate: () => {},
});

// The zoom controls stand in the right-hand margin, so no box of a drawing that fits lies under them.
const FIT = { maxZoom: 1, padding: { top: "24px", right: "64px", bottom: "24px", left: "24px" } } as const;

const MIN_ZOOM = 0.2;
/** Box text stays readable down to here; only the user goes below it. */
const MIN_FIT_ZOOM = 0.8;

/**
 * Where the map stands by itself in a canvas of this size: the whole drawing, centred, or, when that would take
 * it below `MIN_FIT_ZOOM`, at that zoom from its top-left corner.
 */
function startView(rects: ReadonlyMap<string, Rect>, width: number, height: number): Viewport {
  const all = [...rects.values()];
  const x = Math.min(...all.map((r) => r.x));
  const y = Math.min(...all.map((r) => r.y));
  const bounds = {
    x,
    y,
    width: Math.max(...all.map((r) => r.x + r.width)) - x,
    height: Math.max(...all.map((r) => r.y + r.height)) - y,
  };
  const whole = getViewportForBounds(bounds, width, height, MIN_ZOOM, FIT.maxZoom, FIT.padding);
  if (whole.zoom >= MIN_FIT_ZOOM) return whole;
  return {
    x: parseInt(FIT.padding.left) - x * MIN_FIT_ZOOM,
    y: parseInt(FIT.padding.top) - y * MIN_FIT_ZOOM,
    zoom: MIN_FIT_ZOOM,
  };
}

const focusVisible = (element: Element) => element.matches(":focus-visible");

function NodeCard({ data, positionAbsoluteX: x, positionAbsoluteY: y, width = 0, height = 0 }: NodeProps) {
  const node = data["node"] as DrawnNode;
  const url = usePathsUrl();
  const { scoped, activate } = useContext(MapContext);
  const { setCenter, getZoom } = useReactFlow();
  const { namespace, endpoint } = node.group;
  return (
    <Link
      to={url.scopeTo(namespace !== undefined ? { namespace: [namespace] } : { endpoint })}
      // A press on a link is a click on it, never the start of a pan.
      className={node.network ? "map-node map-node-network nopan" : "map-node nopan"}
      draggable={false}
      onFocus={(e) => {
        activate(node.id);
        // A node reached by keyboard may be out of view.
        if (focusVisible(e.currentTarget)) void setCenter(x + width / 2, y + height / 2, { zoom: getZoom() });
      }}
    >
      <span className="map-name" title={node.name}>
        {node.name}
      </span>
      {node.detail !== undefined && <span className="map-detail">{node.detail}</span>}
      {node.notes.map((note) => (
        <span key={`${note.side} ${note.reach}`} className="map-note">
          <VerdictIcon verdict={REACH_VERDICT[note.reach]} />
          <span>{noteText(note, scoped)}</span>
        </span>
      ))}
    </Link>
  );
}

function BoxCard({ data }: NodeProps) {
  const name = data["name"] as string;
  const url = usePathsUrl();
  return (
    <div className="map-box">
      <Link to={url.scopeTo({ namespace: [name] })} className="map-box-name nopan" title={name} draggable={false}>
        {name}
      </Link>
    </div>
  );
}

const NODE_TYPES: NodeTypes = { node: NodeCard, box: BoxCard };

function arrowText(arrow: DrawnArrow, from: MapNode, to: MapNode): string {
  const counts = VERDICTS.filter((v) => arrow.counts[v] > 0).map((v) => `${formatCount(arrow.counts[v])} ${v}`);
  return `${from.name} to ${to.name}: ${REACH_LABEL[arrow.reach].toLowerCase()}, ${counts.join(", ")}`;
}

/** One arrow. Memoised on primitives and stable objects, so a hover redraws only the arrows whose look changes. */
const ArrowLink = memo(function ArrowLink(props: {
  arrow: DrawnArrow;
  from: MapNode;
  to: MapNode;
  a: Rect;
  b: Rect;
  /** The spread of its two ends, as numbers so that an unchanged arrow compares equal. */
  endFrom: number;
  endTo: number;
  faded: boolean;
  isOpen: boolean;
  scoped: boolean;
}) {
  const { arrow, from, to, a, b, endFrom, endTo, faded, isOpen, scoped } = props;
  const url = usePathsUrl();
  // Where an arrow leads: a workload pair to its paths, a namespace arrow to the map from one end to the other.
  let target: To;
  if (scoped) {
    target = url.pairTo({ source: from.id, destination: to.id });
  } else {
    const source = from.group.namespace;
    const destination = to.group.namespace;
    target = url.scopeTo({
      ...(source !== undefined ? { sourceNamespace: [source] } : { source: from.group.endpoint }),
      ...(destination !== undefined ? { destinationNamespace: [destination] } : { destination: to.group.endpoint }),
    });
  }
  const { line, head } = arrowShape(a, b, { from: endFrom, to: endTo });
  const text = arrowText(arrow, from, to);
  return (
    <Link
      to={target}
      className={[`map-arrow map-arrow-${arrow.reach} nopan`, faded && "map-arrow-faded", isOpen && "map-arrow-open-pair"]
        .filter(Boolean)
        .join(" ")}
      aria-label={text}
      {...(scoped && { "data-path": arrow.id })}
    >
      <title>{text}</title>
      <path className="map-hit" d={line} />
      <path className="map-line" d={line} />
      <path className="map-head" d={head} />
    </Link>
  );
});

function Arrows(props: {
  drawing: Drawing;
  rects: ReadonlyMap<string, Rect>;
  active: string | undefined;
  scoped: boolean;
  /** The pair whose panel is open, or was open last: its arrow is drawn whatever the notes say. */
  open: string | undefined;
  kept: string | undefined;
}) {
  const { drawing, rects, active, scoped, open, kept } = props;
  const nodes = new Map(drawing.nodes.map((n) => [n.id, n]));
  const touching = (a: DrawnArrow) => a.source === active || a.destination === active;
  // A workload arrow's id is its pair's text.
  const shown = drawing.arrows.filter((a) => a.atRest || touching(a) || a.id === open || a.id === kept);
  const ends = spreadEnds(shown, rects);

  return (
    <svg className="map-arrows" width="1" height="1">
      {shown.map((arrow) => {
        const from = nodes.get(arrow.source);
        const to = nodes.get(arrow.destination);
        const a = rects.get(arrow.source);
        const b = rects.get(arrow.destination);
        if (!from || !to || !a || !b) return null;
        const e = ends.get(arrow.id);
        return (
          <ArrowLink
            key={arrow.id}
            arrow={arrow}
            from={from}
            to={to}
            a={a}
            b={b}
            endFrom={e?.from ?? 0}
            endTo={e?.to ?? 0}
            faded={active !== undefined && !touching(arrow)}
            isOpen={arrow.id === open}
            scoped={scoped}
          />
        );
      })}
    </svg>
  );
}

/** The drawing on a pannable canvas, once it is laid out; `layoutKey` names the request the drawing came from. */
export default function MapCanvas(props: { layoutKey: string; drawing: Drawing; scoped: boolean; open: string | undefined }) {
  const { layoutKey, drawing, scoped, open } = props;
  const layout = useQuery({
    queryKey: ["map-layout", layoutKey],
    queryFn: () => layoutDrawing(drawing),
    staleTime: Infinity,
    retry: false,
    // Nothing is fetched from the server, so being offline does not hold it back.
    networkMode: "always",
  });
  const [active, setActive] = useState<string>();
  // Kept after the panel closes, so that the focus can return to an arrow the notes would hide.
  const [kept, setKept] = useState(open);
  if (open !== undefined && open !== kept) setKept(open);
  // Stable, so that a change of the pointed-at box does not re-render every box through the context.
  const activate = useCallback((id: string) => {
    setActive(id);
    setKept(undefined);
  }, []);
  const context = useMemo(() => ({ scoped, activate }), [scoped, activate]);

  // The DOM's own event: React works out a leave from where the pointer went, and takes a move onto the
  // arrows for one when the browser does not say where.
  const watchPointer = useCallback((canvas: HTMLDivElement | null) => {
    const clear = () => setActive(undefined);
    canvas?.addEventListener("mouseleave", clear);
    return () => canvas?.removeEventListener("mouseleave", clear);
  }, []);

  const fill = useFillWindow();
  const flow = useRef<Pick<ReactFlowInstance, "setViewport">>(null);
  const element = useRef<HTMLDivElement>(null);
  const laidOut = layout.data?.rects;
  const place = useCallback(() => {
    const canvas = element.current;
    // A hidden canvas has no size to place the drawing in.
    if (!laidOut || !canvas || canvas.clientWidth === 0) return;
    void flow.current?.setViewport(startView(laidOut, canvas.clientWidth, canvas.clientHeight));
  }, [laidOut]);
  // Places the drawing again whenever the canvas changes size.
  const refit = useCallback(
    (canvas: HTMLDivElement) => {
      let frame = 0;
      const observer = new ResizeObserver(() => {
        cancelAnimationFrame(frame);
        // A frame later, when React Flow has taken in the new size.
        frame = requestAnimationFrame(place);
      });
      observer.observe(canvas);
      return () => {
        cancelAnimationFrame(frame);
        observer.disconnect();
      };
    },
    [place],
  );

  const canvas = useCallback(
    (node: HTMLDivElement | null) => {
      if (!node) return () => {};
      element.current = node;
      const cleanups = [watchPointer(node), fill(node), refit(node)];
      return () => cleanups.forEach((clean) => clean());
    },
    [watchPointer, fill, refit],
  );

  if (layout.error) {
    return (
      <LoadError
        title="Could not draw the map."
        body="The layout could not run in this browser. Try again, or use the list."
        error={layout.error}
        onRetry={() => void layout.refetch()}
      />
    );
  }
  if (!layout.data) {
    return (
      <div className="ui-card map-waiting" ref={fill}>
        Drawing the map…
      </div>
    );
  }

  const { nodes, rects } = layout.data;
  const leave = (e: FocusEvent<HTMLDivElement>) => {
    // A blur towards nothing is left alone: it comes with a pointer press too, and would remove the arrow before
    // its click. The section takes focus on every link click, so it is not leaving; a link above or below is.
    const to = e.relatedTarget;
    if (to && !e.currentTarget.contains(to) && to !== e.currentTarget.closest("section")) setActive(undefined);
  };
  return (
    <MapContext.Provider value={context}>
      <div className="map-canvas" ref={canvas} onBlur={leave}>
        <ReactFlow
          nodes={nodes}
          edges={[]}
          nodeTypes={NODE_TYPES}
          onInit={(instance) => {
            flow.current = instance;
            place();
          }}
          onNodeMouseEnter={(_, node: Node) => {
            if (node.type === "node") activate(node.id);
          }}
          onPaneClick={() => {
            setActive(undefined);
            setKept(undefined);
          }}
          minZoom={MIN_ZOOM}
          nodesDraggable={false}
          nodesConnectable={false}
          nodesFocusable={false}
          elementsSelectable={false}
          zoomOnScroll={false}
          preventScrolling={false}
          disableKeyboardA11y
          deleteKeyCode={null}
          proOptions={{ hideAttribution: true }}
        >
          <ViewportPortal>
            <Arrows drawing={drawing} rects={rects} active={active} scoped={scoped} open={open} kept={kept} />
          </ViewportPortal>
          <Controls showInteractive={false} position="bottom-right" fitViewOptions={FIT} />
        </ReactFlow>
      </div>
    </MapContext.Provider>
  );
}
