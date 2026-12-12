import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { formatWhen } from "../src/lib/time";
import { advance, fakeClock, fixture, hold, problem500, renderPage, until } from "./environments-helpers";
import {
  testOverviewH2,
  testOverviewHas,
  testOverviewLacks,
  testOverviewPage,
  testOverviewProblem,
  testOverviewQueryH2,
  testOverviewSetup,
  testOverviewSquash,
} from "./overview-helpers";

const api = testOverviewSetup();
const ENV = "cluster-namespaces";
const noWorkloads = (ids: string) =>
  `No workloads were found in ${ids}. The registered paths hold no workload manifests at this commit. ` +
  "Check the path and the branch in the registration.";
const PARTIAL = "The result is partial. Paths that an incomplete input reaches are shown as unknown.";
const TIMEOUT = "The analysis did not finish within its time budget.";
const IN_LOG = "The cause is in the server log.";
const NOT_LOADED = "The cause could not be loaded.";
const UNCHECKED = "Changes since then have not been checked.";

const later = () => fakeClock(new Date(2026, 11, 10, 12, 0, 0));
const when = (iso: string) => formatWhen(iso, new Date());
const has = (s: string) => testOverviewHas(s);
const lacks = (s: string) => testOverviewLacks(s);
const open = (env = ENV) => renderPage({ path: "/e/" + env });
const resultShown = () => until(() => screen.getByRole("img", { name: /^Paths:/ }));

function stale() {
  later();
  const list = api.useList("environments-failed-attempt");
  return list.items[0] as { baseline: { createdAt: string }; latestAttempt: { createdAt: string } };
}

describe("failed latest analysis", () => {
  it("says when, why, and which result is shown", async () => {
    const env = stale();
    open();
    await until(() => has(TIMEOUT));
    has(
      `The latest analysis failed · ${when(env.latestAttempt.createdAt)}. ${TIMEOUT} ` +
        `Showing the result from ${when(env.baseline.createdAt)}. ${UNCHECKED}`,
    );
    expect(lacks("(commit")).toBe(true);
    expect(api.analysisCalls(25)).toBe(1);
  });

  it("names the commit of the shown result when known", async () => {
    const env = stale();
    const a = fixture("analysis-1");
    for (const input of a.inputs) input.revision = "abc1234def5678abc1234def5678abc1234def56";
    api.setAnalysis(1, a);
    open();
    await until(() => has(`Showing the result from ${when(env.baseline.createdAt)} (commit abc1234). ${UNCHECKED}`));
  });

  it("without a timeout problem points at the server log", async () => {
    stale();
    const failed = fixture("analysis-25-failed");
    failed.problems = [];
    api.setAnalysis(25, failed);
    open();
    await until(() => has(IN_LOG));
    expect(lacks(TIMEOUT)).toBe(true);
  });

  it.each([
    ["500", problem500],
    ["unreachable", "network" as const],
  ])("keeps the strip when the attempt is %s", async (_t, reply) => {
    stale();
    api.analyses.set(25, reply);
    open();
    await until(() => has(NOT_LOADED));
    has("The latest analysis failed");
    has(UNCHECKED);
    expect(testOverviewH2("Result")).toBeInTheDocument();
    expect(screen.queryByRole("alert")?.textContent ?? "").not.toContain("Could not load this analysis.");
  });

  it("shows no cause while the attempt is loading", async () => {
    stale();
    const h = hold();
    api.analyses.set(25, h.reply);
    open();
    await until(() => has(UNCHECKED));
    for (const cause of [TIMEOUT, IN_LOG, NOT_LOADED]) expect(lacks(cause)).toBe(true);
    h.release({ body: fixture("analysis-25-failed") });
    await until(() => has(TIMEOUT));
  });

  it("comes before the partial strip of the shown result", async () => {
    const list = fixture("environments-failed-attempt");
    list.items[0].baseline.status = "partial";
    api.setList(list);
    const a = fixture("analysis-1");
    a.status = "partial";
    api.setAnalysis(1, a);
    open();
    await until(() => has("The result is partial."));
    const page = testOverviewPage();
    expect(page.indexOf(testOverviewSquash("The latest analysis failed"))).toBeLessThan(
      page.indexOf(testOverviewSquash("The result is partial.")),
    );
  });
});

describe("first analysis failed", () => {
  it("says there is no result yet", async () => {
    later();
    const list = api.useList("environments-first-failed");
    api.setAnalysis(1, fixture("analysis-1-failed"));
    open();
    const at = when(list.items[0].latestAttempt.createdAt);
    await until(() => has(`The first analysis failed · ${at}. ${TIMEOUT} There is no result to show yet.`));
    expect(testOverviewQueryH2("Result")).toBeNull();
    expect(lacks("The latest analysis failed")).toBe(true);
  });
});

describe("no workloads", () => {
  it("says so and shows No paths", async () => {
    api.setAnalysis(1, fixture("analysis-1-no-workloads"));
    open();
    await until(() => has(noWorkloads("data/store")));
    has("No paths");
  });

  it("replaces the partial strip", async () => {
    const a = fixture("analysis-3");
    a.endpoints = a.endpoints.filter((e: { kind: string }) => e.kind !== "workload");
    api.setAnalysis(3, a);
    open("kinds");
    await until(() => has(noWorkloads("shop/app")));
    expect(lacks("The result is partial.")).toBe(true);
  });

  it("is not shown when nothing was read", async () => {
    const a = fixture("analysis-1-no-workloads");
    a.inputs = [];
    api.setAnalysis(1, a);
    open();
    await until(() => has("No paths"));
    expect(lacks("No workloads were found")).toBe(true);
  });

  it("is not shown when there are workloads", async () => {
    open();
    await resultShown();
    expect(lacks("No workloads were found")).toBe(true);
    expect(lacks("The result is partial.")).toBe(true);
  });
});

describe("partial", () => {
  const OUTSIDE = "A kind that changes what the network allows is outside the model.";
  const PODS = "A kind creates pods the model does not see.";
  const TGB = "k8s:elbv2.k8s.aws/TargetGroupBinding/edge/web";
  const INGRESS = "k8s:networking.k8s.io/Ingress/edge/web";
  const ROLLOUT = "k8s:argoproj.io/Rollout/rollouts/canary";

  it("names the partial causes only", async () => {
    open("kinds");
    await until(() => has(PARTIAL));
    has(`${TGB} · ${OUTSIDE}`);
    has(`${INGRESS} · ${OUTSIDE}`);
    has(`${ROLLOUT} · ${PODS}`);
    expect(lacks("CiliumNetworkPolicy")).toBe(true);
    expect(lacks("Certificate/app/tls")).toBe(true);
    expect(lacks("and 1 more")).toBe(true);
  });

  it("shows the first 3 causes and counts the rest", async () => {
    const a = fixture("analysis-3");
    a.problems.push(
      { reason: "render-failed", subject: "shop/extra-one" },
      { reason: "source-unread", subject: "shop/extra-two" },
    );
    api.setAnalysis(3, a);
    open("kinds");
    await until(() => has(PARTIAL));
    has(`${TGB} · ${OUTSIDE}`);
    has(`${ROLLOUT} · ${PODS}`);
    has("and 2 more");
    expect(lacks("shop/extra-one")).toBe(true);
    expect(lacks("shop/extra-two")).toBe(true);
  });

  it("an unknown status has no partial strip", async () => {
    const list = fixture("environments");
    list.items[0].baseline.status = "no_preview";
    api.setList(list);
    const a = fixture("analysis-1");
    a.status = "no_preview";
    api.setAnalysis(1, a);
    open();
    await resultShown();
    await until(() => screen.getByText("no_preview"));
    expect(lacks("The result is partial.")).toBe(true);
  });

  it("a done result with only warnings has no strip", async () => {
    open("expectations");
    await resultShown();
    expect(lacks("The result is partial.")).toBe(true);
    expect(lacks("analysis failed")).toBe(true);
    expect(lacks("No workloads were found")).toBe(true);
  });
});

describe("a new analysis arrives", () => {
  const AT = "2026-12-10T08:00:00Z";
  const NOTICE = "Updated to the analysis from";
  function publish(listName: string) {
    const a = fixture("analysis-2");
    a.id = 9;
    a.createdAt = AT;
    api.setAnalysis(9, a);
    const list = fixture(listName);
    list.items[0].baseline = { id: 9, status: "done", createdAt: AT };
    api.setList(list);
  }
  const notice = () => screen.getAllByRole("status").find((el) => el.textContent?.includes(NOTICE));

  it("switches the content and says so for 10 s", async () => {
    later();
    open();
    await resultShown();
    expect(lacks(NOTICE)).toBe(true);
    await advance(5200);
    expect(lacks(NOTICE)).toBe(true);
    publish("environments");
    await advance(5000);
    await until(() => has("Findings · 3"), 2000);
    expect(notice()).toHaveTextContent(`${NOTICE} ${when(AT)}`);
    await advance(6000);
    expect(notice()).toBeDefined();
    await advance(5000);
    expect(lacks(NOTICE)).toBe(true);
    has("Findings · 3");
  });

  it("each arrival gets its own 10 s", async () => {
    const AT10 = "2026-12-09T08:00:00Z";
    expect(when(AT10)).not.toBe(when(AT));
    later();
    open();
    await resultShown();
    publish("environments");
    await until(() => expect(notice()).toHaveTextContent(`${NOTICE} ${when(AT)}`), 6000);
    const first = Date.now();
    // The second arrival lands on the next poll, well inside the first notice's 10 s.
    const a = fixture("analysis-1");
    a.id = 10;
    a.createdAt = AT10;
    api.setAnalysis(10, a);
    const list = fixture("environments");
    list.items[0].baseline = { id: 10, status: "done", createdAt: AT10 };
    api.setList(list);
    await until(() => expect(notice()).toHaveTextContent(`${NOTICE} ${when(AT10)}`), 6000);
    const second = Date.now();
    expect(second - first).toBeLessThan(8000);
    await advance(first + 10_500 - Date.now());
    expect(notice()).toHaveTextContent(`${NOTICE} ${when(AT10)}`);
    await advance(second + 10_200 - Date.now());
    expect(lacks(NOTICE)).toBe(true);
  });

  it("also when the first analysis arrives during the visit", async () => {
    later();
    api.useList("environments-no-analysis");
    open();
    await until(() => has("data/store"));
    expect(testOverviewQueryH2("Result")).toBeNull();
    publish("environments-no-analysis");
    await advance(5200);
    await until(() => has("Findings · 3"), 2000);
    expect(testOverviewH2("Result")).toBeInTheDocument();
    expect(notice()).toHaveTextContent(`${NOTICE} ${when(AT)}`);
  });
});

describe("data out of date", () => {
  const NOTE = /Can't reach the Suiro server\. Showing data from 12:00\./;
  const note = () => screen.getAllByRole("status").map((el) => el.textContent ?? "").join(" | ");

  it("after a failed list poll keeps the content and clears on the next success", async () => {
    later();
    open();
    await resultShown();
    api.list = "network";
    await advance(5200);
    await until(() => expect(note()).toMatch(NOTE), 5000);
    expect(testOverviewH2("Result")).toBeInTheDocument();
    has("data/store");
    expect(screen.queryByRole("alert")).toBeNull();
    api.setList(fixture("environments"));
    await advance(5200);
    await until(() => expect(lacks("Showing data from")).toBe(true));
  });

  it("never dates the data after now when it arrives between clock ticks", async () => {
    // Mounted at 23:59:50: successful polls cross midnight before a 30 s tick can move the page's clock.
    fakeClock(new Date(2026, 11, 9, 23, 59, 50));
    open();
    await resultShown();
    await advance(15_500);
    api.list = "network";
    await advance(5000);
    await until(() => has("Showing data from"), 1500);
    expect(note()).toMatch(/Can't reach the Suiro server\. Showing data from 00:00\./);
    expect(lacks("Showing data from 10 Dec")).toBe(true);
  });

  it("names an HTTP error", async () => {
    later();
    open();
    await resultShown();
    api.list = problem500;
    await advance(5200);
    await until(() => has("The Suiro server returned an error (HTTP 500). Showing data from 12:00."));
    has("data/store");
  });

  it("also after a failed sources poll", async () => {
    later();
    open();
    await resultShown();
    await until(() => has("data/store"));
    api.sources.set(ENV, testOverviewProblem("sources-cluster-namespaces-error", 500));
    await advance(5200);
    await until(() => has("The Suiro server returned an error (HTTP 500). Showing data from 12:00."));
    api.setSources(ENV, fixture("sources-cluster-namespaces-connected"));
    await advance(5200);
    await until(() => expect(lacks("Showing data from")).toBe(true));
  });

  it("replaces the new-analysis notice", async () => {
    later();
    open();
    await resultShown();
    const a = fixture("analysis-2");
    a.id = 9;
    api.setAnalysis(9, a);
    const list = fixture("environments");
    list.items[0].baseline.id = 9;
    api.setList(list);
    await advance(5200);
    await until(() => has("Updated to the analysis from"), 2000);
    api.list = problem500;
    await advance(5000);
    await until(() => has("Showing data from"), 2000);
    expect(lacks("Updated to the analysis from")).toBe(true);
  });
});
