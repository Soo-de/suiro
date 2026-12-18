import { describe, expect, it } from "vitest";
import type { AnalysisSummary, Endpoint } from "../src/api/types";
import { draw, namespaceGraph, noteText, workloadGraph } from "../src/pages/paths/map/graph";
import {
  testMapAll,
  testMapAtRest,
  testMapCounts,
  testMapDefault,
  testMapEndpoints,
  testMapGraph,
  testMapNode,
  testMapNotes,
  testMapPath,
  testMapPaths24,
  testMapSummary,
  type MapSpec,
  type MapVerdict,
} from "./map-helpers";

const NS = ["ns:analytics", "ns:data", "ns:marketing", "ns:sandbox"];
const NETWORKS = ["ep:external-private", "ep:internet", "ep:link-local"];
const ids = (xs: { id: string }[]) => xs.map((x) => x.id).sort();

describe("namespaceGraph", () => {
  it("has a node per namespace and per other endpoint, and an arrow per edge", () => {
    const g = namespaceGraph(testMapSummary(1));
    expect(ids(g.nodes)).toEqual([...NS, ...NETWORKS].sort());
    expect(g.arrows).toHaveLength(32);
    const arrow = (id: string) => g.arrows.find((a) => a.id === id)!;
    expect(arrow("ns:sandbox → ns:data")).toMatchObject({
      source: "ns:sandbox",
      destination: "ns:data",
      counts: testMapCounts({ unknown: 2 }),
      reach: "unknown",
    });
    expect(arrow("ns:marketing → ns:data").reach).toBe("blocked");
    expect(arrow("ns:analytics → ns:data").reach).toBe("open");
  });

  it("names namespaces with their workload count and networks as external", () => {
    const g = namespaceGraph(testMapSummary(1));
    const by = (id: string) => g.nodes.find((n) => n.id === id)!;
    expect(by("ns:data")).toMatchObject({ name: "data", detail: "1 workload", network: false, group: { namespace: "data" } });
    expect(by("ep:internet")).toMatchObject({
      name: "internet",
      detail: "external",
      network: true,
      group: { endpoint: "internet" },
    });
    const d = namespaceGraph(testMapSummary(24)).nodes.find((n) => n.id === "ns:default")!;
    expect(d.detail).toBe("10 workloads");
  });

  it("shows a hidden endpoint as its raw key and 'hidden endpoint'", () => {
    const g = namespaceGraph(testMapSummary(1));
    const summary = testMapSummary(1);
    summary.endpoints = summary.endpoints.filter((e) => e.key !== "external-private");
    const h = namespaceGraph(summary);
    expect(ids(h.nodes)).toEqual(ids(g.nodes));
    expect(h.nodes.find((n) => n.id === "ep:external-private")).toMatchObject({
      name: "external-private",
      detail: "hidden endpoint",
    });
  });
});

describe("workloadGraph", () => {
  const index = testMapEndpoints(testMapSummary(1));
  const reader = "k8s:apps/Deployment/analytics/reader";
  const db = "k8s:apps/Deployment/data/db";

  it("sums the rows of a pair and puts workloads in their namespace's box", () => {
    const g = workloadGraph(
      [
        testMapPath(reader, db, "allow", 1),
        testMapPath(reader, db, "allow", 2),
        testMapPath(reader, db, "deny", 3),
        testMapPath("internet", db, "deny"),
      ],
      index,
    );
    expect(ids(g.nodes)).toEqual([reader, db, "internet"].sort());
    expect(g.arrows).toHaveLength(2);
    expect(g.arrows.find((a) => a.id === `${reader} → ${db}`)).toMatchObject({
      source: reader,
      destination: db,
      counts: testMapCounts({ allow: 2, deny: 1 }),
      reach: "partly",
    });
    const node = (id: string) => g.nodes.find((n) => n.id === id)!;
    expect(node(db)).toMatchObject({ name: "db", box: "data", network: false });
    expect(node(db).detail).toBeUndefined();
    expect(node("internet").box).toBeUndefined();
    expect(node("internet").network).toBe(true);
  });

  it("takes the namespace from the endpoints, not from the key", () => {
    const moved = new Map<string, Endpoint>(index);
    moved.set(db, { ...index.get(db)!, namespace: "elsewhere" });
    const g = workloadGraph([testMapPath(reader, db, "allow")], moved);
    expect(g.nodes.find((n) => n.id === db)!.box).toBe("elsewhere");
  });

  it("shows a hidden endpoint with its raw key", () => {
    const g = workloadGraph([testMapPath("who-knows", db, "allow")], index);
    expect(g.nodes.find((n) => n.id === "who-knows")).toMatchObject({ name: "who-knows", detail: "hidden endpoint" });
  });

  it.each<[string, MapVerdict[], string]>([
    ["allow only", ["allow", "allow"], "open"],
    ["allow and deny", ["allow", "deny"], "partly"],
    ["allow and unknown", ["allow", "unknown"], "partly"],
    ["placement only", ["placement"], "partly"],
    ["placement and deny", ["placement", "deny"], "partly"],
    ["unknown and deny", ["unknown", "deny"], "unknown"],
    ["unknown only", ["unknown"], "unknown"],
    ["deny only", ["deny", "deny"], "blocked"],
  ])("reach of %s", (_name, verdicts, reach) => {
    const g = workloadGraph(
      verdicts.map((v, i) => testMapPath(reader, db, v, i + 1)),
      index,
    );
    expect(g.arrows).toHaveLength(1);
    expect(g.arrows[0]!.reach).toBe(reach);
  });
});

/** `open` open arrows and one arrow per entry of `rest`, all into "d". */
const into = (open: number, rest: Partial<Record<MapVerdict, number>>[] = []) =>
  testMapGraph([
    ...Array.from({ length: open }, (_, i): MapSpec => [`s${i}`, "d", { allow: 1 }]),
    ...rest.map((c, i): MapSpec => [`r${i}`, "d", c]),
  ]);

describe("draw: words for the rule, arrows for exceptions", () => {
  it("draws 5 open arrows of 6", () => {
    const d = draw(into(5, [{ unknown: 1 }]), testMapDefault);
    expect(testMapNotes(d, "d")).toEqual([]);
    expect(testMapAtRest(d)).toHaveLength(6);
  });

  it("says 6 of 7 open arrows in words, with the count, and draws the exception", () => {
    const d = draw(into(6, [{ unknown: 1 }]), testMapDefault);
    expect(testMapNotes(d, "d")).toEqual(["Open to 6 of 7 sources"]);
    expect(testMapNode(d, "d").notes).toEqual([{ reach: "open", side: "in", count: 6, total: 7 }]);
    expect(testMapAtRest(d)).toEqual(["r0 → d"]);
    expect(d.arrows).toHaveLength(7);
  });

  it("draws the only source", () => {
    const d = draw(into(1), testMapDefault);
    expect(testMapNotes(d, "d")).toEqual([]);
    expect(testMapAtRest(d)).toEqual(["s0 → d"]);
  });

  it.each([2, 5, 6])("says 'every source' when all %i are open", (n) => {
    const d = draw(into(n), testMapDefault);
    expect(testMapNotes(d, "d")).toEqual(["Open to every source"]);
    expect(testMapAtRest(d)).toEqual([]);
  });

  it("counts arrows the verdicts hide into the total", () => {
    const few = draw(into(2, [{ deny: 1 }]), testMapDefault);
    expect(testMapNotes(few, "d")).toEqual([]);
    expect(few.filteredOut).toBe(1);
    const many = draw(into(6, [{ deny: 1 }]), testMapDefault);
    expect(testMapNotes(many, "d")).toEqual(["Open to 6 of 7 sources"]);
  });

  it("words partly open, unknown and blocked arrivals", () => {
    const partly = into(0, [{ allow: 1, deny: 1 }, { placement: 1 }]);
    expect(testMapNotes(draw(partly, testMapDefault), "d")).toEqual(["Partly open to every source"]);
    const unknown = into(0, [{ unknown: 1 }, { unknown: 1, deny: 1 }]);
    expect(testMapNotes(draw(unknown, testMapDefault), "d")).toEqual(["Unknown from every source"]);
    const blocked = into(0, [{ deny: 1 }, { deny: 2 }]);
    expect(testMapNotes(draw(blocked, testMapAll), "d")).toEqual(["Blocked from every source"]);
  });

  it("puts no words on a source that is open or partly open to everything", () => {
    const open = testMapGraph([
      ["s", "a", { allow: 1 }],
      ["s", "b", { allow: 1 }],
      ["s", "c", { allow: 1 }],
    ]);
    expect(testMapNotes(draw(open, testMapDefault), "s")).toEqual([]);
    const partly = testMapGraph([
      ["s", "a", { allow: 1, deny: 1 }],
      ["s", "b", { placement: 1 }],
    ]);
    expect(testMapNotes(draw(partly, testMapDefault), "s")).toEqual([]);
  });

  it("words unknown and blocked departures", () => {
    const unknown = testMapGraph([
      ["s", "a", { unknown: 1 }],
      ["s", "b", { unknown: 1 }],
    ]);
    const d = draw(unknown, testMapDefault);
    expect(testMapNotes(d, "s")).toEqual(["Unknown to every destination"]);
    expect(testMapAtRest(d)).toEqual([]);
    const blocked = testMapGraph(
      Array.from({ length: 8 }, (_, i): MapSpec => ["s", `t${i}`, i < 6 ? { deny: 1 } : { allow: 1 }]),
    );
    const drawn = draw(blocked, testMapAll);
    expect(testMapNotes(drawn, "s")).toEqual(["Blocked to 6 of 8 destinations"]);
    expect(testMapAtRest(drawn)).toEqual(["s → t6", "s → t7"]);
  });

  it("keeps the arrows of the chosen verdicts only, and names the nodes left without one", () => {
    const g = testMapGraph([
      ["a", "b", { allow: 1, unknown: 1 }],
      ["c", "d", { deny: 1 }],
    ]);
    const d = draw(g, ["unknown"]);
    expect(ids(d.arrows)).toEqual(["a → b"]);
    expect(d.filteredOut).toBe(1);
    expect(ids(d.nodes)).toEqual(["a", "b"]);
    expect([...d.unconnected].sort()).toEqual(["c", "d"]);
    const none = draw(g, ["placement"]);
    expect(none.arrows).toEqual([]);
    expect(none.nodes).toEqual([]);
    expect(none.filteredOut).toBe(2);
  });

  it("gives the same result for the same input", () => {
    const g = () => namespaceGraph(testMapSummary(3));
    expect(g()).toEqual(g());
    expect(draw(g(), testMapDefault)).toEqual(draw(g(), testMapDefault));
  });
});

describe("noteText", () => {
  it.each([
    ["open", "in", "Open to every source"],
    ["partly", "in", "Partly open to every source"],
    ["unknown", "in", "Unknown from every source"],
    ["blocked", "in", "Blocked from every source"],
    ["unknown", "out", "Unknown to every destination"],
    ["blocked", "out", "Blocked to every destination"],
  ] as const)("%s %s", (reach, side, text) => {
    expect(noteText({ reach, side, count: 4, total: 4 }, false)).toBe(text);
    expect(noteText({ reach, side, count: 4, total: 4 }, true)).toBe(`${text} shown`);
  });

  it("counts a part of the whole, ending in 'shown' when scoped", () => {
    expect(noteText({ reach: "open", side: "in", count: 18, total: 20 }, false)).toBe("Open to 18 of 20 sources");
    expect(noteText({ reach: "blocked", side: "out", count: 18, total: 20 }, true)).toBe(
      "Blocked to 18 of 20 destinations shown",
    );
  });
});

describe("recorded analyses", () => {
  const drawn = (s: AnalysisSummary) => draw(namespaceGraph(s), testMapDefault);

  it("analysis 1: two arrows, six boxes open to every source, three blocked pairs", () => {
    const d = drawn(testMapSummary(1));
    expect(testMapAtRest(d)).toEqual(["ns:analytics → ns:data", "ns:sandbox → ns:data"]);
    expect(d.arrows.filter((a) => a.atRest).map((a) => a.reach).sort()).toEqual(["open", "unknown"]);
    expect(d.filteredOut).toBe(3);
    expect(d.nodes).toHaveLength(7);
    expect(d.unconnected).toEqual([]);
    const open = ids(d.nodes.filter((n) => testMapNotes(d, n.id).includes("Open to every source")));
    expect(open).toEqual(["ns:analytics", "ns:marketing", "ns:sandbox", ...NETWORKS].sort());
    expect(testMapNotes(d, "ns:data")).toEqual([]);
  });

  it("analysis 2: payments is partly open to every source; three arrows", () => {
    const d = drawn(testMapSummary(2));
    expect(testMapNotes(d, "ns:payments")).toEqual(["Partly open to every source"]);
    expect(testMapAtRest(d)).toHaveLength(3);
  });

  it("analysis 3: six arrows; calico is unknown from and to everything", () => {
    const d = drawn(testMapSummary(3));
    expect(testMapAtRest(d)).toHaveLength(6);
    expect(testMapAtRest(d)).toContain("ns:app → ns:app");
    expect(testMapNotes(d, "ns:calico")).toEqual(["Unknown from every source", "Unknown to every destination"]);
  });

  it("analysis 24 workloads: no arrow at rest, boxes open to 9 of 11 sources shown", () => {
    const paths = testMapPaths24();
    expect(paths).toHaveLength(280);
    const d = draw(workloadGraph(paths, testMapEndpoints(testMapSummary(24))), testMapDefault);
    expect(testMapAtRest(d)).toEqual([]);
    expect(testMapNotes(d, "k8s:apps/StatefulSet/default/db", true)).toContain("Open to 9 of 11 sources shown");
    expect(testMapNotes(d, "k8s:core/Pod/default/nginx", true)).toEqual([
      "Unknown from every source shown",
      "Unknown to every destination shown",
    ]);
  });
});
