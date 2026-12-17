import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import index from "../src/mocks/fixtures/index.json";
import { scenarios } from "../src/mocks/handlers";
import { until } from "./environments-helpers";
import { testOverviewHas } from "./overview-helpers";
import {
  testPathsCellText,
  testPathsLoaded,
  testPathsOpen,
  testPathsSee,
  testPathsSetup,
} from "./paths-helpers";

const api = testPathsSetup();

const fixtureFiles = Object.keys(import.meta.glob("../src/mocks/fixtures/!(index).json"));

/** Opens a scenario and fails on any request it has no fixture for. */
async function open(scenario: string, path: string, rows: number) {
  const missing = vi.spyOn(console, "error");
  api.use(scenario);
  testPathsOpen(path);
  const got = await testPathsLoaded(rows);
  await until(() => expect(api.reasons().length).toBeGreaterThan(0));
  expect(missing.mock.calls.filter((c) => String(c[0]).startsWith("mock: no fixture"))).toEqual([]);
  return got;
}
const whys = (rows: HTMLElement[]) => {
  const n = new Map<string, number>();
  for (const r of rows) {
    const why = testPathsCellText(r, 4);
    if (why) n.set(why, (n.get(why) ?? 0) + 1);
  }
  return Object.fromEntries(n);
};

describe("recorded scenarios", () => {
  it("placement: 14 paths, a bar and the address ranges in Why", async () => {
    const rows = await open("placement", "/e/np-ipblock-masked/paths", 14);
    testPathsSee("14 paths");
    expect(screen.getByRole("img", { name: "Paths: 0 allow, 12 deny, 2 placement, 0 unknown" })).toBeInTheDocument();
    expect(Object.keys(whys(rows))).toContain("Allowedfrom1of6addressrangesofexternal-private");
  });

  it("hidden-endpoint: the hidden end reads as hidden", async () => {
    await open("hidden-endpoint", "/e/cluster-namespaces/paths", 64);
    testOverviewHas("hidden endpoint");
  });

  it("unknown-values: the unknown code raw and the protocol as it comes", async () => {
    const rows = await open("unknown-values", "/e/cluster-namespaces/paths", 64);
    expect(whys(rows)).toHaveProperty("future-code", 1);
    expect(rows.some((r) => testPathsCellText(r, 2).startsWith("sctp/"))).toBe(true);
  });

  it("long-name: asks analysis 5", async () => {
    await open("long-name", `/e/payments-platform-production-eu-west-1-blue-green/paths`, 64);
    expect(api.lists()[0]).toContain("/api/v1/analyses/5/paths");
  });

  it("partial: the Why column per reason", async () => {
    const rows = await open("partial", "/e/kinds/paths", 90);
    expect(whys(rows)).toEqual({
      Policykindunsupported: 40,
      Workloadkindunsupported: 18,
      "Policykindunsupported+1": 8,
    });
  });
});

describe("fixture index", () => {
  it("lists every fixture once", () => {
    const listed = (index as { file: string }[]).map((f) => f.file).sort();
    expect(listed).toEqual(fixtureFiles.map((f) => f.split("/").pop()!).sort());
  });

  it.each([
    "paths-many", "paths-next-error", "paths-error", "paths-bad-request", "environment-removed", "placement",
    "hidden-endpoint", "enforcement-unknown", "deny-undetermined", "many-policies", "explain-unavailable",
    "explain-timeout", "detail-error", "svc-mapping", "input-problem", "new-analysis", "mixed",
  ])("has the scenario %s", (name) => {
    expect(scenarios).toHaveProperty([name]);
  });
});
