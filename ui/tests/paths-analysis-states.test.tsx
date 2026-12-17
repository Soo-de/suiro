import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { formatWhen } from "../src/lib/time";
import { advance, fakeClock, fixture, until, where } from "./environments-helpers";
import { testOverviewH1, testOverviewHas, testOverviewLacks } from "./overview-helpers";
import {
  fakePathsGate,
  fakePathsOn,
  fakePathsProblem,
  fakePathsReply,
  testPathsAll,
  testPathsBusy,
  testPathsLoaded,
  testPathsNS4,
  testPathsOpen,
  testPathsQuery,
  testPathsQueryButton,
  testPathsQueryTable,
  testPathsSetup,
} from "./paths-helpers";

const api = testPathsSetup();
const PAGE = "/e/cluster-namespaces/paths";
const AT = "2026-12-09T15:55:32.736971Z";
const later = () => fakeClock(new Date(2026, 11, 10, 12, 0, 0));
const when = (iso: string) => formatWhen(iso, new Date());
const see = (s: string) => until(() => testOverviewHas(s), 40_000);
const lacks = (s: string) => expect(testOverviewLacks(s)).toBe(true);
const link = (name: string) => screen.getByRole("link", { name });
const PARTIAL = "The result is partial. Paths that an incomplete input reaches are shown as unknown.";
const UPDATED = "Updated to the analysis from";

const noAnalysisRequests = () => {
  expect(api.summaries()).toEqual([]);
  expect(api.lists()).toEqual([]);
};

describe("analysis states", () => {
  it("shows a skeleton while the environment list loads", async () => {
    const gate = fakePathsGate();
    api.server.use(
      fakePathsOn("/api/v1/environments", async () => {
        await gate.wait;
        return fakePathsReply(fixture("environments"));
      }),
    );
    testPathsOpen();
    await until(() => expect(testPathsBusy()).not.toBeNull());
    noAnalysisRequests();
    expect(testPathsQueryButton(/^Source: /)).toBeNull();
    gate.open();
    await testPathsLoaded(64);
  });

  it("offers Retry when the environment list fails, and Retry asks again", async () => {
    api.use("list-error");
    testPathsOpen();
    await see("Could not load this analysis.");
    noAnalysisRequests();
    api.use("default");
    screen.getByRole("button", { name: "Retry" }).click();
    await testPathsLoaded(64);
  });

  it("shows the unreachable server the same way", async () => {
    api.use("unreachable");
    testPathsOpen();
    await see("Could not load this analysis.");
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });

  it("waits for the first analysis without asking for one", async () => {
    api.use("analyzing");
    testPathsOpen();
    await see("Paths appear after the first analysis.");
    noAnalysisRequests();
    expect(testPathsQueryTable()).toBeNull();
  });

  it("says the first analysis failed, with a link to Overview and no attempt request", async () => {
    later();
    api.use("first-failed");
    testPathsOpen();
    await see(`The first analysis failed · ${when(AT)}. There is no result to show yet.`);
    expect(link("See causes on Overview")).toHaveAttribute("href", "/e/cluster-namespaces");
    await advance(500);
    noAnalysisRequests();
    expect(testPathsQueryTable()).toBeNull();
  });

  it("shows the older result under a failed latest attempt, without asking for it", async () => {
    later();
    api.use("failed-attempt");
    testPathsOpen();
    await testPathsLoaded(64);
    testOverviewHas(
      `The latest analysis failed · ${when("2026-12-09T16:10:00Z")}. Showing the result from ${when(AT)}. ` +
        "Changes since then have not been checked.",
    );
    expect(link("See causes on Overview")).toHaveAttribute("href", "/e/cluster-namespaces");
    expect(api.summaries()).toEqual(["/api/v1/analyses/1"]);
  });

  it("shows the partial strip above the list", async () => {
    api.use("partial");
    testPathsOpen("/e/kinds/paths");
    await testPathsLoaded(90);
    testOverviewHas(PARTIAL);
    expect(link("See causes on Overview")).toHaveAttribute("href", "/e/kinds");
  });

  it("cannot load a summary that answers 500", async () => {
    api.use("row-missing");
    testPathsOpen("/e/expectations/paths");
    await see("Could not load this analysis.");
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(api.lists()).toEqual([]);
  });

  it("shows only a skeleton card while the summary loads", async () => {
    const gate = fakePathsGate();
    api.server.use(
      fakePathsOn("/api/v1/analyses/1", async () => {
        await gate.wait;
        return fakePathsReply(fixture("analysis-1"));
      }),
    );
    testPathsOpen();
    await until(() => expect(api.summaries()).toHaveLength(1));
    expect(testPathsBusy()).not.toBeNull();
    expect(testPathsQueryButton(/^Source: /)).toBeNull();
    expect(api.lists()).toEqual([]);
    gate.open();
    await testPathsLoaded(64);
  });

  it("says a vanished analysis is gone, then moves to the new baseline with the filters kept", async () => {
    later();
    let moved = false;
    api.server.use(
      fakePathsOn("/api/v1/environments", () =>
        fakePathsReply(fixture(moved ? "environments-new-analysis" : "environments")),
      ),
      fakePathsOn("/api/v1/analyses/1", () => fakePathsProblem(404, "analysis-not-found")),
      fakePathsOn("/api/v1/analyses/4", () => fakePathsReply(fixture("analysis-4"))),
      fakePathsOn("/api/v1/analyses/4/paths", () =>
        fakePathsReply({ items: testPathsAll().filter((p) => p.verdict === "deny") }),
      ),
    );
    testPathsOpen(PAGE + "?verdict=deny");
    await see("This analysis is no longer available.");
    expect(testPathsQueryButton("Retry")).toBeNull();
    moved = true;
    await see(`${UPDATED} ${when("2026-12-09T16:20:00Z")}`);
    await testPathsLoaded(6);
    expect(where()).toBe(PAGE + "?verdict=deny");
    expect(testPathsQuery(api.lists()[0]!)).toBe("limit=200&" + testPathsNS4 + "&verdict=deny");
    expect(api.lists()[0]).toContain("/analyses/4/paths");
  });

  it("notes the new analysis for 10 s", async () => {
    later();
    await api.fresh("new-analysis");
    testPathsOpen();
    await testPathsLoaded(64);
    lacks(UPDATED);
    await see(`${UPDATED} ${when("2026-12-09T16:20:00Z")}`);
    expect(api.lists().some((l) => l.startsWith("/api/v1/analyses/4/paths"))).toBe(true);
    await testPathsLoaded(64);
    await advance(8_000);
    testOverviewHas(UPDATED);
    await advance(3_000);
    lacks(UPDATED);
  });

  it("keeps the rows and says so when a later list poll fails", async () => {
    fakeClock();
    testPathsOpen();
    await testPathsLoaded(64);
    api.server.use(fakePathsOn("/api/v1/environments", () => Response.error()));
    await see("Can't reach the Suiro server. Showing data from 12:00.");
    await testPathsLoaded(64);
  });

  it("says when the environment is removed and drops the Pages nav", async () => {
    later();
    await api.fresh("environment-removed");
    testPathsOpen();
    await testPathsLoaded(64);
    await see("This environment is no longer registered");
    expect(screen.queryByRole("navigation", { name: "Pages" })).toBeNull();
    expect(testPathsQueryTable()).toBeNull();
  });
});

describe("no paths", () => {
  const NONE = "This analysis has no paths.";

  async function open(scenario: string, path: string, line: string) {
    api.use(scenario);
    testPathsOpen(path);
    await see(line);
    expect(testOverviewH1("Paths")).toBeInTheDocument();
    testOverviewHas("No paths");
    expect(testPathsQueryTable()).toBeNull();
    expect(api.lists()).toEqual([]);
  }

  it("has workloads but no paths", async () => {
    await open("no-paths", "/e/kinds/paths", NONE);
  });

  it("names the read sources that held no workloads, from the live reason table", async () => {
    await open(
      "no-workloads",
      PAGE,
      "No workloads were found in data/store. The registered paths hold no workload manifests at this commit. " +
        "Check the path and the branch in the registration.",
    );
    expect(api.reasons().length).toBeGreaterThan(0);
  });

  it("explains an unread source", async () => {
    await open("no-workloads-unread", PAGE, "This source has no complete read yet.");
    testOverviewHas("data/store");
    testOverviewHas("The Suiro GitHub App is not installed on it");
    lacks("No workloads were found");
    expect(api.sources()).toHaveLength(1);
  });

  it("is not 'No paths' when the endpoints are hidden but the edges have namespaces", async () => {
    const a = fixture("analysis-1");
    a.endpoints = [];
    api.server.use(fakePathsOn("/api/v1/analyses/1", () => fakePathsReply(a)));
    testPathsOpen();
    await testPathsLoaded(64);
    lacks("No paths");
    expect(testPathsQuery(api.lists()[0]!)).toBe("limit=200&" + testPathsNS4);
  });
});
