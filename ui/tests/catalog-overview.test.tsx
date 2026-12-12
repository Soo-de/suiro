// The Overview's source and read problem texts, and the one reasons request of a session.
import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { advance, fakeClock, fixture, problem500, renderPage, until, where, type Doc, type Reply } from "./environments-helpers";
import {
  testOverviewHas,
  testOverviewLacks,
  testOverviewProblem,
  testOverviewSection,
  testOverviewSetup,
} from "./overview-helpers";
import * as h from "./register-helpers";

const api = testOverviewSetup();
const ENV = "cluster-namespaces";

const has = (s: string) => testOverviewHas(s);
const lacks = (s: string) => testOverviewLacks(s);
const read = () => testOverviewSection("What was read");
const open = (env = ENV) => renderPage({ path: "/e/" + env });

const APP_CAUSE =
  "The Suiro GitHub App is not installed on it, its installation does not cover this repository, or the installation is suspended.";
const ACCESS_NEXT =
  "Install the Suiro GitHub App on the repository, add the repository to the installation, or ask your GitHub admin to resume it.";
const WAIT =
  "Suiro has not finished reading this repository since it was registered or changed, or since the server started. " +
  "Nothing to do yet; this updates on its own.";
const READ_ADVICE =
  "The branch or tag may not exist, or the read stopped part way. " +
  "Check the branch or tag in the registration; the detail below has the collector's message.";
const DENIED = "gitcollector: GitHub denied access to the repository";
const UNREAD = "This source has no complete read yet.";
const UNREAD_MSG = "collector reports access-error (access-denied): " + DENIED;
const TIMEOUT =
  "The analysis did not finish within its time budget.";
const TIMEOUT_ADVICE =
  "The environment needs more work than the budget allows; the detail below gives the budget. " +
  "Ask your Suiro admin about the analysis time budget.";
const TIMEOUT_MSG = "analysis did not finish within its time budget of 30s";
const OUTSIDE = "A kind that changes what the network allows is outside the model.";
const OUTSIDE_MSG = "this kind changes what the network allows and is outside the model";
const PARTIAL = "The result is partial.";

/** Serves a mock scenario's environment list, analysis and sources. */
function scenario(list: string, id: number, analysis: string, sources: string) {
  api.useList(list);
  api.setAnalysis(id, fixture(analysis));
  api.setSources(ENV, fixture(sources));
}
const unread = () =>
  scenario("environments-no-workloads-unread", 28, "analysis-28-no-workloads-unread", "sources-cluster-namespaces-access-error");

/** The recorded connected row with some fields replaced; `undefined` removes a field. */
function source(changes: Record<string, unknown>): Doc {
  const body = fixture("sources-cluster-namespaces-connected");
  Object.assign(body.items[0], changes);
  return JSON.parse(JSON.stringify(body)) as Doc;
}

describe("What was read", () => {
  it("S1: connecting says why and that nothing is needed", async () => {
    scenario("environments-no-analysis", 1, "analysis-1", "sources-cluster-namespaces-connecting");
    open();
    await until(() => testOverviewHas(`Not read yet. ${WAIT}`, read()));
  });

  it("S2: access error shows what, advice and the collector message", async () => {
    api.setSources(ENV, fixture("sources-cluster-namespaces-access-error"));
    open();
    await until(() => testOverviewHas("Suiro cannot access this repository.", read()));
    testOverviewHas(`${APP_CAUSE} ${ACCESS_NEXT}`, read());
    testOverviewHas(DENIED, read());
    expect(testOverviewLacks("stays in use", read())).toBe(true);
    expect(testOverviewLacks("access-denied", read())).toBe(true);
  });

  it("an access error without a reason says GitHub refused; a held read stays in use", async () => {
    api.setSources(ENV, source({ state: "access-error", message: DENIED }));
    open();
    await until(() => testOverviewHas("GitHub refused access to the repository.", read()));
    testOverviewHas(`${ACCESS_NEXT} The read from commit 3f9c2a7 stays in use.`, read());
  });

  it("S3: read error with a held read", async () => {
    api.setSources(ENV, fixture("sources-cluster-namespaces-read-error"));
    open();
    await until(() => testOverviewHas("The latest read failed.", read()));
    testOverviewHas(`${READ_ADVICE} The read from commit 3f9c2a7 stays in use.`, read());
    testOverviewHas('gitcollector: target revision not found: "release"', read());
  });

  it("an unknown state shows the state", async () => {
    api.setSources(ENV, source({ state: "future-state", message: "new collector text" }));
    open();
    await until(() => testOverviewHas("future-state", read()));
    testOverviewHas("new collector text", read());
  });

  it("bundle mode: a held read is Read with its commit and no advice", async () => {
    api.setSources(ENV, source({ state: undefined }));
    open();
    await until(() => testOverviewHas("Read · commit 3f9c2a7", read()));
    expect(testOverviewLacks("Nothing to do", read())).toBe(true);
  });

  it("bundle mode: nothing held is Not read yet, with no advice", async () => {
    api.setSources(ENV, fixture("sources-cluster-namespaces"));
    open();
    await until(() => testOverviewHas("Not read yet", read()));
    expect(testOverviewLacks("commit", read())).toBe(true);
    expect(testOverviewLacks("Nothing to do", read())).toBe(true);
  });
});

describe("partial strip", () => {
  it("S5: names the unread source's problem and never No workloads", async () => {
    unread();
    open();
    await until(() => has(`data/store · ${UNREAD} ${APP_CAUSE} ${ACCESS_NEXT} ${UNREAD_MSG}`));
    has(PARTIAL);
    expect(lacks("No workloads")).toBe(true);
    expect(lacks("Check the path")).toBe(true);
  });

  it("S5: falls back to pointing below when the sources cannot be read", async () => {
    unread();
    api.sources.set(ENV, testOverviewProblem("sources-cluster-namespaces-error", 500));
    open();
    await until(() =>
      has(
        `data/store · ${UNREAD} Its first read has not finished, or every read so far failed. ` +
          `See data/store under What was read below. ${UNREAD_MSG}`,
      ),
    );
    expect(lacks("No workloads")).toBe(true);
  });

  it("S6: a readable source without workloads gets the No workloads sentence", async () => {
    api.setAnalysis(1, fixture("analysis-1-no-workloads"));
    open();
    await until(() =>
      has(
        "No workloads were found in data/store. The registered paths hold no workload manifests at this commit. " +
          "Check the path and the branch in the registration.",
      ),
    );
    expect(lacks(PARTIAL)).toBe(true);
  });

  it("a warning does not hide the No workloads sentence", async () => {
    const a = fixture("analysis-1-no-workloads");
    a.problems = [{ reason: "source-stale", subject: "data/store", message: "stale" }];
    api.setAnalysis(1, a);
    open();
    await until(() => has("No workloads were found in data/store."));
  });

  it("S7: an unknown code is shown raw with its message and no advice", async () => {
    scenario("environments-unknown-values", 29, "analysis-29-unknown-values", "sources-cluster-namespaces-connected");
    open();
    await until(() => has("data/store · future-code a reason this version does not know"));
    has(PARTIAL);
    expect(lacks("No workloads")).toBe(true);
  });

  it("partial lines carry the message and its file and line", async () => {
    open("kinds");
    await until(() => has(PARTIAL));
    has(`k8s:elbv2.k8s.aws/TargetGroupBinding/edge/web · ${OUTSIDE} ${OUTSIDE_MSG} · manifests.yaml:16`);
    has(`k8s:networking.k8s.io/Ingress/edge/web · ${OUTSIDE} ${OUTSIDE_MSG} · manifests.yaml:11`);
    has("this kind creates pods the model does not see · manifests.yaml:41");
  });

  it("lists the first three in server order, then counts the rest", async () => {
    const a = fixture("analysis-3");
    a.problems.unshift({ reason: "render-failed", subject: "shop/first", message: "bad yaml", origin: { source: "shop/app", file: "x.yaml" } });
    a.problems.push({ reason: "future-code", subject: "shop/last", message: "later" });
    api.setAnalysis(3, a);
    open("kinds");
    await until(() =>
      has(
        "shop/first · The manifests could not be rendered. A file is not valid YAML, or Helm or Kustomize stopped " +
          "with an error; the location below names it. Fix the file shown below. bad yaml · x.yaml",
      ),
    );
    has("and 2 more");
    has("edge/web ·");
    expect(lacks("Rollout/rollouts/canary")).toBe(true);
    expect(lacks("shop/last")).toBe(true);
  });

  it.each<[string, Reply]>([
    ["answers 500", problem500],
    ["is unreachable", "network"],
  ])("when the reasons request %s, every code counts and the page still works", async (_t, reply) => {
    api.reasons = reply;
    open("kinds");
    // All 8 problems count as input level: 3 listed, 5 counted.
    await until(() => has("and 5 more"));
    has(PARTIAL);
    testOverviewHas("shop/app", read());
    expect(screen.queryByRole("alert")).toBeNull();
    expect(lacks("HTTP 500")).toBe(true);
  });
});

describe("failed strips", () => {
  const firstFailed = (problems?: Doc[]) => {
    api.useList("environments-first-failed");
    const a = fixture("analysis-1-failed");
    if (problems) a.problems = problems;
    api.setAnalysis(1, a);
  };
  const latestFailed = (problems?: Doc[]) => {
    api.useList("environments-failed-attempt");
    const a = fixture("analysis-25-failed");
    if (problems) a.problems = problems;
    api.setAnalysis(25, a);
  };

  it.each([
    ["first", firstFailed],
    ["latest", latestFailed],
  ])("%s: a timeout shows what, advice and detail", async (_t, arrange) => {
    arrange();
    open();
    await until(() => has(TIMEOUT));
    has(TIMEOUT_ADVICE);
    has(TIMEOUT_MSG);
  });

  it.each([
    ["first", firstFailed],
    ["latest", latestFailed],
  ])("%s: an analysis limit shows its own texts", async (_t, arrange) => {
    arrange([{ reason: "analysis-limit", subject: ENV, message: "evaluations limit 10, needed 20" }]);
    open();
    await until(() => has("An analysis limit was reached; some pairs were not computed."));
    has(
      "The detail below names the limit and what the input needed. " +
        "Ask your Suiro admin about the limit; the cut pairs show as unknown.",
    );
    has("evaluations limit 10, needed 20");
  });

  it.each([
    ["first", firstFailed],
    ["latest", latestFailed],
  ])("%s: without a cause points at the server log", async (_t, arrange) => {
    arrange([]);
    open();
    await until(() => has("The cause is in the server log."));
    expect(lacks(TIMEOUT)).toBe(true);
    expect(lacks("Ask your Suiro admin")).toBe(true);
  });

  it("latest: says so when the attempt cannot be loaded", async () => {
    api.useList("environments-failed-attempt");
    api.analyses.set(25, problem500);
    open();
    await until(() => has("The cause could not be loaded."));
    has("The latest analysis failed");
  });
});

describe("reasons request", () => {
  it("is made once across the Overview polls and the register panel", async () => {
    sessionStorage.clear();
    let calls = 0;
    api.reasons = () => {
      calls++;
      return { body: fixture("reasons") };
    };
    fakeClock();
    scenario("environments", 1, "analysis-1", "sources-cluster-namespaces-connected");
    h.testRegSeed(h.testRegStore, { addedAt: new Date().toISOString() });
    renderPage({ path: `/environments?register=status&environment=${ENV}` });
    await h.testRegOpen();
    await until(() => h.testRegControl("Open environment"));
    await until(() => expect(calls).toBe(1));
    h.testRegPress("Open environment");
    await until(() => expect(where()).toBe(`/e/${ENV}`));
    await until(() => testOverviewHas("data/store", read()));
    await advance(31_000);
    expect(calls).toBe(1);
  });
});
