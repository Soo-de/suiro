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
/** The least gap between two things side by side when arrows will appear on hover. */
const ROOM = 72;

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
 * Pushes things that stand side by side at least ROOM apart, inside every box too. ELK knows nothing of the
 * arrows that are not drawn at rest and may leave their ends too close for a curve between them. Only x grows,
 * and things that overlap in x are apart in y, so nothing comes to overlap.
 */
function makeRoom(parent: ElkNode): void {
  const moved: { end: number; newEnd: number }[] = [];
  const children = [...(parent.children ?? [])].sort((a, b) => (a.x ?? 0) - (b.x ?? 0));
  for (const child of children) {
    const { x = 0, width = 0 } = child;
    const boxed = child.children?.length;
    if (boxed) makeRoom(child);
    const grown = boxed ? Math.max(...child.children!.map((c) => (c.x ?? 0) + (c.width ?? 0))) + 12 : width;
    let newX = x;
    for (const before of moved) {
      if (before.end <= x) newX = Math.max(newX, before.newEnd + Math.max(x - before.end, ROOM));
    }
    child.x = newX;
    child.width = grown;
    moved.push({ end: x + width, newEnd: newX + grown });
  }
}

/**
 * Places the drawing: the React Flow nodes, a box before what it holds and child positions relative to it, and
 * the absolute rectangle of every node and box by id. Rejects when the layout cannot run.
 */
export async function layoutDrawing(d: Drawing): Promise<{ nodes: Node[]; rects: Map<string, Rect> }> {
  const laidOut = await layoutGraph(elkGraph(d));
  if (d.arrows.some((a) => !a.atRest)) makeRoom(laidOut);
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

type Side = "left" | "right";

/** The sides of the two rectangles that the arrow from `a` to `b` leaves and enters. */
function sides(a: Rect, b: Rect): [Side, Side] {
  return [b.x + b.width <= a.x ? "left" : "right", b.x >= a.x + a.width ? "left" : "right"];
}

/** Where the two ends of an arrow lie on their sides, as distances below each rectangle's middle. */
export type Ends = { from: number; to: number };

/**
 * Ends for arrows drawn together, by arrow id: those on one side of a rectangle are spread along it, in the
 * order of where they lead, so that no two share a point.
 */
export function spreadEnds(
  arrows: readonly { id: string; source: string; destination: string }[],
  rects: ReadonlyMap<string, Rect>,
): Map<string, Ends> {
  type End = { id: string; end: keyof Ends; other: number; rank: number };
  const groups = new Map<string, { height: number; ends: End[] }>();
  const ends = new Map<string, Ends>();
  const add = (node: string, side: Side, rect: Rect, end: End) => {
    const key = `${side} ${node}`;
    const group = groups.get(key) ?? { height: rect.height, ends: [] };
    group.ends.push(end);
    groups.set(key, group);
  };
  for (const { id, source, destination } of arrows) {
    const a = rects.get(source);
    const b = rects.get(destination);
    if (!a || !b) continue;
    const [out, into] = sides(a, b);
    // Of the two directions of a pair, the one to the right (or down) runs above, at both of its ends.
    const rank = a.x < b.x || (a.x === b.x && a.y <= b.y) ? 0 : 1;
    ends.set(id, { from: 0, to: 0 });
    add(source, out, a, { id, end: "from", other: b.y + b.height / 2, rank });
    add(destination, into, b, { id, end: "to", other: a.y + a.height / 2, rank: a === b ? 2 : rank });
  }
  for (const { height, ends: group } of groups.values()) {
    group.sort((p, q) => p.other - q.other || p.rank - q.rank);
    const step = Math.min(12, (height - 12) / Math.max(1, group.length - 1));
    group.forEach(({ id, end }, i) => {
      ends.get(id)![end] = (i - (group.length - 1) / 2) * step;
    });
  }
  return ends;
}

/**
 * The curve from one rectangle to another and its head; a rectangle to itself gives a loop outside it. Without
 * `ends` the arrow ends next to the middle of each side.
 */
export function arrowShape(a: Rect, b: Rect, ends?: Ends): { line: string; head: string } {
  const [from, to] = sides(a, b);
  const out = from === "left" ? -1 : 1;
  const into = to === "left" ? -1 : 1;
  // The two directions of a pair run side by side, 12 px apart.
  const shift = from === "left" ? 6 : -6;
  const x1 = out === 1 ? a.x + a.width : a.x;
  const x2 = into === 1 ? b.x + b.width : b.x;
  const y1 = a.y + a.height / 2 + (ends ? ends.from : shift);
  const y2 = b.y + b.height / 2 + (ends ? ends.to : a === b ? -shift : shift);
  // Two ends on the same side go round it.
  const bend = out !== into ? Math.abs(x2 - x1) / 2 : 48;
  return {
    line: `M ${x1} ${y1} C ${x1 + out * bend} ${y1}, ${x2 + into * bend} ${y2}, ${x2} ${y2}`,
    head: `M ${x2} ${y2} l ${into * 8} -4 v 8 z`,
  };
}
