import { describe, expect, it } from "vitest";
import type { AnalysisSummary } from "../src/api/types";
import { endpointIndex, endpointName, workloadNamespaces } from "../src/lib/endpoints";
import { fixture } from "./environments-helpers";

const fakePathsSummary = (): AnalysisSummary => fixture("analysis-1") as AnalysisSummary;
const testPathsDb = "k8s:apps/Deployment/data/db";

describe("endpointIndex and endpointName", () => {
  it("indexes by key and names by the endpoint, else the key", () => {
    const index = endpointIndex(fakePathsSummary());
    expect(index.size).toBe(7);
    expect(endpointName(testPathsDb, index.get(testPathsDb))).toBe("db");
    expect(endpointName("k8s:apps/Deployment/shop/wbe", undefined)).toBe("k8s:apps/Deployment/shop/wbe");
  });
});

describe("workloadNamespaces", () => {
  const names = ["analytics", "data", "marketing", "sandbox"];

  it("lists the namespaces sorted with their workload count", () => {
    expect(workloadNamespaces(fakePathsSummary())).toEqual(names.map((name) => ({ name, workloads: 1 })));
  });

  it("comes from the edges, not from the endpoints", () => {
    const s = fakePathsSummary();
    s.endpoints = [];
    expect(workloadNamespaces(s).map((n) => n.name)).toEqual(names);
  });

  it("is empty without edges", () => {
    const s = fakePathsSummary();
    s.edges = [];
    expect(workloadNamespaces(s)).toEqual([]);
  });
});
