import { describe, expect, it } from "vitest";
import type { AnalysisSummary } from "../src/api/types";
import { ignoredNote, keepPathFilters, pathsRequest, readPathFilter, withFilter } from "../src/lib/path-filter";
import { fixture } from "./environments-helpers";

const fakePathsSummary = (): AnalysisSummary => fixture("analysis-1") as AnalysisSummary;
const testPathsRead = (search: string) => readPathFilter(new URLSearchParams(search));
const testPathsNS = ["analytics", "data", "marketing", "sandbox"];
const testPathsDb = "k8s:apps/Deployment/data/db";

describe("readPathFilter", () => {
  it("drops invalid ports and verdicts and lists them in URL order", () => {
    const { filter, ignored } = testPathsRead("?ports=tcp/99999&verdict=open&verdict=deny");
    expect(filter.ports).toBeUndefined();
    expect(filter.verdict).toEqual(["deny"]);
    expect(ignored).toEqual(["ports=tcp/99999", "verdict=open"]);
  });

  it("keeps the first of a repeated endpoint key", () => {
    const { filter, ignored } = testPathsRead("?source=a&source=b");
    expect(filter.source).toBe("a");
    expect(ignored).toEqual(["source=b"]);
  });

  it("deduplicates namespaces and lists an empty one", () => {
    const { filter, ignored } = testPathsRead("?namespace=data&namespace=data&namespace=");
    expect(filter.namespace).toEqual(["data"]);
    expect(ignored).toEqual(["namespace="]);
  });

  it("reads all eight keys", () => {
    const { filter, ignored } = testPathsRead(
      "?namespace=a&sourceNamespace=b&destinationNamespace=c&endpoint=e&source=s&destination=d&ports=udp%2F53&verdict=unknown",
    );
    expect(filter).toEqual({
      namespace: ["a"], sourceNamespace: ["b"], destinationNamespace: ["c"],
      endpoint: "e", source: "s", destination: "d", ports: "udp/53", verdict: ["unknown"],
    });
    expect(ignored).toEqual([]);
  });
});

describe("ignoredNote", () => {
  it("names one entry", () => {
    expect(ignoredNote(["ports=tcp/99999"])).toBe("Ignored an invalid filter from the address: ports=tcp/99999");
  });
  it("lists several", () => {
    expect(ignoredNote(["ports=tcp/99999", "verdict=open"])).toBe(
      "Ignored invalid filters from the address: ports=tcp/99999, verdict=open",
    );
  });
});

describe("withFilter", () => {
  const start = () => new URLSearchParams("namespace=a&ports=tcp%2F1&verdict=deny&x=1");

  it("writes a present key, repeats a list and leaves the others", () => {
    const got = withFilter(start(), { source: testPathsDb, namespace: ["b", "c"] });
    expect(got.get("source")).toBe(testPathsDb);
    expect(got.getAll("namespace")).toEqual(["b", "c"]);
    expect(got.get("ports")).toBe("tcp/1");
    expect(got.getAll("verdict")).toEqual(["deny"]);
    expect(got.get("x")).toBe("1");
  });

  it("deletes a key given as undefined or []", () => {
    const got = withFilter(start(), { ports: undefined, verdict: [] });
    expect(got.has("ports")).toBe(false);
    expect(got.has("verdict")).toBe(false);
    expect(got.getAll("namespace")).toEqual(["a"]);
    expect(got.get("x")).toBe("1");
  });
});

describe("keepPathFilters", () => {
  it("keeps the eight filter and four open-path keys and drops the rest", () => {
    const keys = [
      "namespace", "sourceNamespace", "destinationNamespace", "endpoint", "source", "destination", "ports",
      "verdict", "path.source", "path.destination", "path.ports", "panel",
    ];
    const all = new URLSearchParams([...keys.map((k): [string, string] => [k, k + "-v"]), ["x", "1"], ["register", "details"]]);
    const got = keepPathFilters("?" + all.toString());
    expect(got.startsWith("?")).toBe(true);
    const kept = new URLSearchParams(got);
    expect([...kept.keys()]).toEqual(keys);
    for (const k of keys) expect(kept.get(k)).toBe(k + "-v");
  });

  it("is empty when nothing is kept", () => {
    expect(keepPathFilters("?x=1")).toBe("");
    expect(keepPathFilters("")).toBe("");
  });
});

describe("pathsRequest", () => {
  const request = (search: string, summary = fakePathsSummary()) =>
    pathsRequest(testPathsRead(search).filter, summary);

  it("asks for every workload namespace with no filter", () => {
    const got = request("")!;
    expect(got.query).toEqual({ namespace: testPathsNS, limit: 200 });
    expect(got.missingNamespaces).toEqual([]);
  });

  it.each(["namespace", "sourceNamespace", "destinationNamespace"] as const)(
    "drops a missing %s value and reports it under its key",
    (key) => {
      const got = request(`?${key}=shop`)!;
      expect(got.missingNamespaces).toEqual([{ key, value: "shop" }]);
      expect(got.query).toEqual({ namespace: testPathsNS, limit: 200 });
    },
  );

  it("adds no namespace when another scope key is set", () => {
    for (const search of [`?source=${testPathsDb}`, `?destination=${testPathsDb}`, `?endpoint=${testPathsDb}`]) {
      const got = request(search)!;
      expect(got.query).not.toHaveProperty("namespace");
      expect(got.query).toHaveProperty("limit", 200);
    }
  });

  it("sorts arrays and orders verdicts", () => {
    const got = request("?namespace=sandbox&namespace=data&verdict=unknown&verdict=deny&verdict=allow&verdict=placement")!;
    expect(got.query).toEqual({
      namespace: ["data", "sandbox"],
      verdict: ["allow", "deny", "placement", "unknown"],
      limit: 200,
    });
  });

  it("makes no request without a known namespace", () => {
    const s = fakePathsSummary();
    s.edges = [];
    expect(request("", s)).toBeUndefined();
  });

  it("takes namespaces from the edges even when endpoints hides a workload", () => {
    const s = fakePathsSummary();
    s.endpoints = s.endpoints.filter((e) => e.kind !== "workload");
    expect(request("", s)!.query).toEqual({ namespace: testPathsNS, limit: 200 });
  });
});
