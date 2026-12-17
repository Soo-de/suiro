import { describe, expect, it } from "vitest";
import type { AnalysisSummary } from "../src/api/types";
import { endpointIndex } from "../src/lib/endpoints";
import { countLine, exactCounts, footerLine } from "../src/lib/path-counts";
import { readPathFilter } from "../src/lib/path-filter";
import { fixture } from "./environments-helpers";

const testPathsSummary = fixture("analysis-1") as AnalysisSummary;
const testPathsDb = "k8s:apps/Deployment/data/db";
const testPathsExact = (search: string) =>
  exactCounts(testPathsSummary.edges, endpointIndex(testPathsSummary), readPathFilter(new URLSearchParams(search)).filter);
const c = (allow: number, deny: number, placement: number, unknown: number) => ({ allow, deny, placement, unknown });

describe("exactCounts", () => {
  it.each<[string, ReturnType<typeof c>]>([
    ["", c(56, 6, 0, 2)],
    ["?namespace=data", c(14, 6, 0, 2)],
    ["?sourceNamespace=analytics&destinationNamespace=data", c(2, 0, 0, 0)],
    ["?endpoint=internet", c(14, 2, 0, 0)],
    ["?source=internet", c(6, 2, 0, 0)],
    ["?namespace=data&endpoint=internet", c(2, 2, 0, 0)],
  ])("counts %j", (search, want) => {
    expect(testPathsExact(search)).toEqual(want);
  });

  it("is not exact with a port filter", () => {
    expect(testPathsExact("?ports=tcp%2F5432")).toBeUndefined();
  });

  it.each(["source", "destination", "endpoint"])("is not exact for a workload or unknown %s", (key) => {
    expect(testPathsExact(`?${key}=${testPathsDb}`)).toBeUndefined();
    expect(testPathsExact(`?${key}=k8s%3Aapps%2FDeployment%2Fshop%2Fwbe`)).toBeUndefined();
  });
});

describe("countLine", () => {
  const exact = c(56, 6, 0, 2);

  it("shows the exact total", () => {
    expect(countLine(exact, [], 64, false)).toBe("64 paths");
    expect(countLine(c(0, 1, 0, 0), [], 1, false)).toBe("1 path");
  });

  it("shows the selected verdicts of the total", () => {
    expect(countLine(exact, ["deny"], 6, false)).toBe("6 of 64 paths");
    expect(countLine(exact, ["deny", "unknown"], 8, false)).toBe("8 of 64 paths");
  });

  it("counts loaded rows when not exact", () => {
    expect(countLine(undefined, [], 200, true)).toBe("200 paths loaded · more available");
    expect(countLine(undefined, [], 38, false)).toBe("38 paths");
  });
});

describe("footerLine", () => {
  it("shows loaded of the filtered total when exact", () => {
    expect(footerLine(c(200, 80, 0, 0), [], 200)).toBe("Showing 200 of 280");
    expect(footerLine(c(300, 250, 0, 0), ["deny"], 200)).toBe("Showing 200 of 250");
  });
  it("shows loaded rows otherwise", () => {
    expect(footerLine(undefined, [], 200)).toBe("200 paths loaded");
  });
});
