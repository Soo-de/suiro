import type { Node } from "@xyflow/react";
import type { ElkExtendedEdge, ElkNode, LayoutOptions } from "elkjs/lib/elk-api";
import { layoutGraph } from "./elk";
import type { Drawing } from "./graph";

export type Rect = { x: number; y: number; width: number; height: number };

const NODE_WIDTH = 248;
const OPTIONS: LayoutOptions = {
  "elk.algorithm": "layered",
  "elk.direction": "RIGHT",
  "elk.layered.spacing.nodeNodeBetweenLayers": "96",
  "elk.spacing.nodeNode": "24",
  "elk.spacing.componentComponent": "24",
  "elk.aspectRatio": "1.8",
  "elk.layered.considerModelOrder.strategy": "NODES_AND_EDGES",
};
const BOX_OPTIONS: LayoutOptions = { ...OPTIONS, "elk.padding": "[top=40,left=12,bottom=12,right=12]" };
const BOX_PREFIX = "box:";

type Parent = ElkNode & { children: ElkNode[]; edges: ElkExtendedEdge[] };

const edge = (id: string, source: string, target: string): ElkExtendedEdge => ({
  id,
  sources: [source],
  targets: [target],
});

/** The drawing as ELK reads it: one child per namespace box and per node outside a box. */
function elkGraph(d: Drawing): Parent {
  const root: Parent = { id: "root", layoutOptions: OPTIONS, children: [], edges: [] };
  const boxes = new Map<string, Parent>();
  /** The top-level child that holds each node. */
  const top = new Map<string, string>();

  for (const node of d.nodes) {
    const child = { id: node.id, width: NODE_WIDTH, height: 32 + (node.detail ? 16 : 0) + 20 * node.notes.length };
    if (node.box === undefined) {
      root.children.push(child);
      top.set(node.id, node.id);
      continue;
    }
    const id = `${BOX_PREFIX}${node.box}`;
    let box = boxes.get(id);
    if (!box) {
      box = { id, layoutOptions: BOX_OPTIONS, children: [], edges: [] };
      boxes.set(id, box);
      root.children.push(box);
    }
    box.children.push(child);
    top.set(node.id, id);
  }

  const between = new Set<string>();
  for (const { id, source, destination, atRest } of d.arrows) {
    if (!atRest || source === destination) continue;
    const from = top.get(source);
    const to = top.get(destination);
    if (from === undefined || to === undefined) continue;
    const inside = from === to ? boxes.get(from) : undefined;
    if (inside) {
      inside.edges.push(edge(id, source, destination));
    } else if (!between.has(`${from} ${to}`)) {
      between.add(`${from} ${to}`);
      root.edges.push(edge(id, from, to));
    }
  }
  return root;
}

/**
 * Places the drawing: the React Flow nodes, a box before what it holds and child positions relative to it, and
 * the absolute rectangle of every node and box by id. Rejects when the layout cannot run.
 */
export async function layoutDrawing(d: Drawing): Promise<{ nodes: Node[]; rects: Map<string, Rect> }> {
  const laidOut = await layoutGraph(elkGraph(d));
  const drawn = new Map(d.nodes.map((n) => [n.id, n]));
  const nodes: Node[] = [];
  const rects = new Map<string, Rect>();

  const place = (child: ElkNode, parent?: Rect & { id: string }) => {
    const { id, x = 0, y = 0, width = 0, height = 0 } = child;
    const rect = { x: x + (parent?.x ?? 0), y: y + (parent?.y ?? 0), width, height };
    rects.set(id, rect);
    const node = drawn.get(id);
    nodes.push({
      id,
      type: node ? "node" : "box",
      position: { x, y },
      width,
      height,
      data: node ? { node } : { name: id.slice(BOX_PREFIX.length) },
      ...(parent && { parentId: parent.id }),
    });
    for (const inner of child.children ?? []) place(inner, { ...rect, id });
  };
  for (const child of laidOut.children ?? []) place(child);
  return { nodes, rects };
}

/** The curve from one rectangle to another and its head; a rectangle to itself gives a loop outside it. */
export function arrowShape(a: Rect, b: Rect): { line: string; head: string } {
  const right = b.x >= a.x + a.width;
  const left = b.x + b.width <= a.x;
  const out = left ? -1 : 1;
  const into = right ? -1 : 1;
  // The two directions of a pair run side by side, 12 px apart.
  const shift = left ? 6 : -6;
  const x1 = out === 1 ? a.x + a.width : a.x;
  const x2 = into === 1 ? b.x + b.width : b.x;
  const y1 = a.y + a.height / 2 + shift;
  const y2 = b.y + b.height / 2 + (a === b ? -shift : shift);
  const bend = right || left ? Math.abs(x2 - x1) / 2 : 48;
  return {
    line: `M ${x1} ${y1} C ${x1 + out * bend} ${y1}, ${x2 + into * bend} ${y2}, ${x2} ${y2}`,
    head: `M ${x2} ${y2} l ${into * 8} -4 v 8 z`,
  };
}
