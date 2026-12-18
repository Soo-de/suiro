// The map's recordings and mock scenarios. Their shape against openapi.yaml is checked by fixtures.test.ts.
import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { apiGet } from "../src/api/client";
import index from "../src/mocks/fixtures/index.json";
import { until, type Doc } from "./environments-helpers";
import { testOverviewHas } from "./overview-helpers";
import { testMapDrawn, testMapNodeLink, testMapUser } from "./map-dom-helpers";
import { testPathsDb, testPathsOpen, testPathsSetup } from "./paths-helpers";

const api = testPathsSetup();

type Fx = { request: { method: string; url: string }; status: number; body: Doc };
const files = import.meta.glob<Fx>(["../src/mocks/fixtures/*.json", "!../src/mocks/fixtures/index.json"], {
  eager: true,
  import: "default",
});
const fx = (name: string): Fx => {
  const f = files[`../src/mocks/fixtures/${name}.json`];
  if (!f) throw new Error("no fixture " + name);
  return f;
};
const numbered = (prefix: string, n: number) =>
  Array.from({ length: n }, (_, i) => `${prefix}-${String(i + 1).padStart(2, "0")}`);
const queryOf = (url: string) => new URL(url, "http://x").searchParams;
const canonical = (q: URLSearchParams) => [...q].map(([k, v]) => `${k}=${v}`).sort().join("&");

/** The rows of a full recording that `listPaths` would return for this query. */
function filtered(all: Doc[], q: URLSearchParams): Doc[] {
  const ns = (key: string): string => (key.startsWith("k8s:") ? (key.split("/")[2] ?? "") : "");
  const inList = (name: string, key: string) => q.getAll(name).length === 0 || q.getAll(name).includes(ns(key));
  return all.filter(({ key: { source: s, destination: d } }: Doc) => {
    const either = q.getAll("namespace");
    return (
      (either.length === 0 || either.includes(ns(s)) || either.includes(ns(d))) &&
      inList("sourceNamespace", s) &&
      inList("destinationNamespace", d) &&
      (!q.has("source") || q.get("source") === s) &&
      (!q.has("destination") || q.get("destination") === d) &&
      (!q.has("endpoint") || q.get("endpoint") === s || q.get("endpoint") === d)
    );
  });
}

/** Every scope a click on analysis 1's maps can ask for: 4 + 1 namespaces, 7 endpoints, one per edge. */
function scopes1(): string[] {
  const summary = fx("analysis-1").body;
  const out: URLSearchParams[] = [];
  for (const n of ["analytics", "data", "marketing", "sandbox"]) out.push(new URLSearchParams({ namespace: n }));
  out.push(new URLSearchParams([["namespace", "data"], ["namespace", "sandbox"]]));
  for (const e of summary.endpoints) out.push(new URLSearchParams({ endpoint: e.key }));
  for (const { source: s, destination: d } of summary.edges) {
    const q = new URLSearchParams();
    if (s.namespace) q.set("sourceNamespace", s.namespace);
    else q.set("source", s.endpoint);
    if (d.namespace) q.set("destinationNamespace", d.namespace);
    else q.set("destination", d.endpoint);
    out.push(q);
  }
  for (const q of out) q.set("limit", "1000");
  return out.map(canonical).sort();
}

const asQuery = (q: URLSearchParams) =>
  Object.fromEntries([...new Set(q.keys())].map((k) => [k, q.getAll(k).length > 1 ? q.getAll(k) : q.get(k)!]));
const get = (url: string) => apiGet(new URL(url, "http://x").pathname, asQuery(queryOf(url)));

describe("map recordings", () => {
  it("lists every one in the index", () => {
    const listed = (index as { file: string }[]).map((i) => i.file);
    for (const name of [...numbered("map-1-rec", 44), ...numbered("map-3-rec", 4), "map-24-default", "analysis-24-large"]) {
      expect(listed).toContain(`${name}.json`);
    }
  });

  it("records every scope of analysis 1 once", () => {
    const recorded = numbered("map-1-rec", 44).map((n) => {
      const { url } = fx(n).request;
      expect(url.startsWith("/api/v1/analyses/1/paths?")).toBe(true);
      expect(url.endsWith("&limit=1000")).toBe(true);
      return canonical(queryOf(url));
    });
    expect(recorded.sort()).toEqual(scopes1());
  });

  it("answers each like the full path list filtered the same way", () => {
    const all = fx("paths-1").body.items;
    for (const name of numbered("map-1-rec", 44)) {
      const f = fx(name);
      expect(f.status, name).toBe(200);
      expect(f.body, name).toEqual({ items: filtered(all, queryOf(f.request.url)) });
    }
  });

  it("records the four namespaces of analysis 3", () => {
    const all = fx("paths-3").body.items;
    const names = numbered("map-3-rec", 4).map((name) => {
      const f = fx(name);
      expect(f.request.url).toMatch(/^\/api\/v1\/analyses\/3\/paths\?namespace=[a-z]+&limit=1000$/);
      expect(f.body, name).toEqual({ items: filtered(all, queryOf(f.request.url)) });
      return queryOf(f.request.url).get("namespace")!;
    });
    expect(names.sort()).toEqual(["app", "calico", "cilium", "rollouts"]);
  });

  it("records the 280 paths of the default namespace of analysis 24", () => {
    const f = fx("map-24-default");
    expect(f.request.url).toBe("/api/v1/analyses/24/paths?namespace=default&limit=1000");
    expect(f.body.items).toHaveLength(280);
    expect(f.body.next).toBeUndefined();
  });

  it("derives the large analysis by the default to default allow count alone", () => {
    const expected = structuredClone(fx("analysis-24").body);
    const inner = expected.edges.find(
      (e: Doc) => e.source.namespace === "default" && e.destination.namespace === "default",
    );
    inner.verdicts.allow = 8000;
    expect(fx("analysis-24-large").body).toEqual(expected);
    expect(fx("analysis-24-large").request.url).toBe("/api/v1/analyses/24");
  });
});

describe("mock scenarios with the map", () => {
  it.each([
    ["default", numbered("map-1-rec", 44)],
    ["partial", numbered("map-3-rec", 4)],
    ["paths-many", ["map-24-default"]],
  ])("%s answers its recordings", async (scenario, names) => {
    api.use(scenario);
    for (const name of names) expect(await get(fx(name).request.url), name).toEqual(fx(name).body);
  });

  const missing = () => {
    const spy = vi.spyOn(console, "error");
    return () => spy.mock.calls.filter((c) => String(c[0]).startsWith("mock: no fixture"));
  };

  it("default: the map opens into a namespace without an unrecorded request", async () => {
    const lost = missing();
    testPathsOpen("/e/cluster-namespaces/paths?view=map");
    await testMapDrawn();
    await testMapUser().click(testMapNodeLink("namespace", "data"));
    await until(() => testMapNodeLink("endpoint", testPathsDb));
    expect(lost()).toEqual([]);
  });

  it("default: marketing to data shows the all-blocked map", async () => {
    const lost = missing();
    testPathsOpen("/e/cluster-namespaces/paths?view=map&sourceNamespace=marketing&destinationNamespace=data");
    await until(() => testOverviewHas("Every path in this view is blocked."));
    expect(lost()).toEqual([]);
  });

  it("partial: a namespace of analysis 3 is drawn", async () => {
    const lost = missing();
    api.use("partial");
    testPathsOpen("/e/kinds/paths?view=map&namespace=calico");
    await testMapDrawn();
    expect(lost()).toEqual([]);
  });

  it("paths-many: the workload map of default", async () => {
    const lost = missing();
    api.use("paths-many");
    testPathsOpen("/e/workloads/paths?view=map&namespace=default");
    await testMapDrawn();
    expect(testMapNodeLink("endpoint", "k8s:apps/StatefulSet/default/db")).toHaveTextContent(
      "Open to 9 of 11 sources shown",
    );
    expect(lost()).toEqual([]);
  });

  it("map-too-large says so without asking for paths", async () => {
    api.use("map-too-large");
    testPathsOpen("/e/workloads/paths?view=map&namespace=default");
    await until(() => expect(screen.getByText(/This view has 8,168 paths, too many to draw\./)).toBeInTheDocument());
    expect(api.lists()).toEqual([]);
  });

  it("map-error fails the data namespace only", async () => {
    api.use("map-error");
    testPathsOpen("/e/cluster-namespaces/paths?view=map&namespace=data");
    await until(() => testOverviewHas("Could not load all paths for the map."));
    expect(await get("/api/v1/analyses/1/paths?namespace=analytics&limit=1000")).toBeDefined();
  });
});
