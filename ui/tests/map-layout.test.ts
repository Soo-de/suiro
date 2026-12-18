import { describe, expect, it } from "vitest";
import { draw, namespaceGraph, workloadGraph } from "../src/pages/paths/map/graph";
import { arrowShape, layoutDrawing } from "../src/pages/paths/map/layout";
import {
  testMapDefault,
  testMapEndpoints,
  testMapPaths24,
  testMapSummary,
  type Drawing,
} from "./map-helpers";

type Rect = { x: number; y: number; width: number; height: number };
const numbers = (path: string): number[] => (path.match(/-?\d+(?:\.\d+)?/g) ?? []).map(Number);
/** The six points of "M x1 y1 C c1x c1y, c2x c2y, x2 y2" and the arrow head "M x y l dx -4 v 8 z". */
const curve = (a: Rect, b: Rect) => {
  const { line, head } = arrowShape(a, b);
  expect(line).toMatch(/^\s*M[^MC]*C[^MC]*$/);
  const [x1, y1, c1x, c1y, c2x, c2y, x2, y2] = numbers(line) as [number, number, number, number, number, number, number, number];
  return { x1, y1, c1x, c1y, c2x, c2y, x2, y2, head: numbers(head) };
};

const rect = (x: number, y: number): Rect => ({ x, y, width: 248, height: 48 });

describe("arrowShape", () => {
  const left = rect(0, 100);
  const right = rect(600, 100);

  it("leaves the right side and enters the left side, with a head pointing right", () => {
    const c = curve(left, right);
    expect(c).toMatchObject({ x1: 248, y1: 118, c1x: 424, c1y: 118, c2x: 424, c2y: 118, x2: 600, y2: 118 });
    expect(c.head).toEqual([600, 118, -8, -4, 8]);
  });

  it("draws the other direction of the pair as a parallel line", () => {
    const c = curve(right, left);
    expect(c).toMatchObject({ x1: 600, y1: 130, c1x: 424, c2x: 424, x2: 248, y2: 130 });
    expect(c.head).toEqual([248, 130, 8, -4, 8]);
    expect(c.y1 - curve(left, right).y1).toBe(12);
  });

  it("draws a pair with itself as a loop outside the box", () => {
    const box = rect(0, 100);
    const c = curve(box, box);
    expect(c).toMatchObject({ x1: 248, y1: 118, c1x: 296, c2x: 296, x2: 248, y2: 130 });
    expect(c.head).toEqual([248, 130, 8, -4, 8]);
  });

  it("goes round on the right side for two boxes in one column", () => {
    const c = curve(rect(0, 0), rect(0, 200));
    expect(c).toMatchObject({ x1: 248, c1x: 296, c2x: 296, x2: 248 });
    expect(c.y2).toBeGreaterThan(c.y1);
  });
});

type Spec = { id: string; box?: string; detail?: string; notes?: number };
function drawing(nodes: Spec[], arrows: [string, string, boolean][] = []): Drawing {
  return {
    nodes: nodes.map(({ notes = 0, ...n }) => ({
      ...n,
      group: { endpoint: n.id },
      name: n.id,
      network: false,
      notes: Array.from({ length: notes }, () => ({ reach: "open" as const, side: "in" as const, count: 6, total: 7 })),
    })),
    arrows: arrows.map(([source, destination, atRest]) => ({
      id: `${source} → ${destination}`,
      source,
      destination,
      counts: { allow: 1, deny: 0, placement: 0, unknown: 0 },
      reach: "open" as const,
      atRest,
    })),
    unconnected: [],
    filteredOut: 0,
  };
}

const overlap = (a: Rect, b: Rect) =>
  a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;

describe("layoutDrawing", () => {
  it("sizes a node by its detail and notes", async () => {
    const { nodes, rects } = await layoutDrawing(
      drawing([{ id: "plain" }, { id: "detailed", detail: "1 workload" }, { id: "noted", detail: "external", notes: 2 }]),
    );
    expect(nodes).toHaveLength(3);
    expect(rects.get("plain")).toMatchObject({ width: 248, height: 32 });
    expect(rects.get("detailed")).toMatchObject({ width: 248, height: 48 });
    expect(rects.get("noted")).toMatchObject({ width: 248, height: 88 });
    for (const n of nodes) {
      expect(n.type).toBe("node");
      expect(n).toMatchObject({ width: 248, height: rects.get(n.id)!.height });
      expect(n.position).toEqual({ x: rects.get(n.id)!.x, y: rects.get(n.id)!.y });
    }
  });

  it("places the two ends of a drawn arrow left to right, 96 apart", async () => {
    const { rects } = await layoutDrawing(drawing([{ id: "a" }, { id: "b" }], [["a", "b", true]]));
    expect(rects.get("b")!.x - (rects.get("a")!.x + 248)).toBeGreaterThanOrEqual(96);
  });

  it("does not let an arrow that is not drawn at rest shape the layout", async () => {
    const { rects } = await layoutDrawing(drawing([{ id: "a" }, { id: "b" }], [["a", "b", false]]));
    expect(rects.get("b")!.x - (rects.get("a")!.x + 248)).toBeLessThan(96);
    expect(overlap(rects.get("a")!, rects.get("b")!)).toBe(false);
  });

  it("lays out each namespace box by itself, parents first, children inside", async () => {
    const d = drawing(
      [
        { id: "w1", box: "data" },
        { id: "w2", box: "data" },
        { id: "w3", box: "app" },
        { id: "internet", detail: "external" },
      ],
      [
        ["w1", "w2", true],
        ["w3", "w1", true],
        ["internet", "w3", true],
        ["w2", "w2", true],
      ],
    );
    const { nodes, rects } = await layoutDrawing(d);
    const boxes = nodes.filter((n) => n.type === "box");
    expect(boxes).toHaveLength(2);
    expect(nodes.filter((n) => n.type === "node")).toHaveLength(4);
    const parentOf = (id: string) => nodes.find((n) => n.id === id)!.parentId;
    expect(parentOf("w1")).toBe(parentOf("w2"));
    expect(parentOf("w1")).not.toBe(parentOf("w3"));
    expect(parentOf("internet")).toBeUndefined();

    for (const id of ["w1", "w2", "w3"]) {
      const child = nodes.find((n) => n.id === id)!;
      const box = boxes.find((b) => b.id === child.parentId)!;
      expect(nodes.indexOf(box)).toBeLessThan(nodes.indexOf(child));
      const outer = rects.get(box.id)!;
      const inner = rects.get(id)!;
      expect(inner.x).toBeCloseTo(outer.x + child.position.x);
      expect(inner.y).toBeCloseTo(outer.y + child.position.y);
      expect(child.position.x).toBeGreaterThanOrEqual(12);
      expect(child.position.y).toBeGreaterThanOrEqual(40);
      expect(inner.x + inner.width).toBeLessThanOrEqual(outer.x + outer.width - 12 + 0.5);
      expect(inner.y + inner.height).toBeLessThanOrEqual(outer.y + outer.height - 12 + 0.5);
    }
    // Inside a box and between boxes the arrows run left to right.
    expect(rects.get("w2")!.x).toBeGreaterThan(rects.get("w1")!.x + 248);
    const data = rects.get(parentOf("w1")!)!;
    const app = rects.get(parentOf("w3")!)!;
    expect(data.x).toBeGreaterThan(app.x + app.width);
    expect(overlap(data, app)).toBe(false);
    expect(overlap(rects.get("internet")!, app)).toBe(false);
  });

  it.each([
    ["namespace map of analysis 3", () => draw(namespaceGraph(testMapSummary(3)), testMapDefault)],
    [
      "workload map of analysis 24",
      () => draw(workloadGraph(testMapPaths24(), testMapEndpoints(testMapSummary(24))), testMapDefault),
    ],
  ])("gives the same positions for the same input, without overlaps: %s", async (_name, make) => {
    const first = await layoutDrawing(make());
    const second = await layoutDrawing(make());
    expect([...second.rects]).toEqual([...first.rects]);
    const positions = (r: typeof first) => r.nodes.map((n) => [n.id, n.position.x, n.position.y]);
    expect(positions(second)).toEqual(positions(first));
    const leaves = first.nodes.filter((n) => n.type === "node").map((n) => first.rects.get(n.id)!);
    for (const [i, a] of leaves.entries()) {
      for (const b of leaves.slice(i + 1)) expect(overlap(a, b)).toBe(false);
    }
  });
});
