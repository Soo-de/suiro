import "@testing-library/jest-dom/vitest";
import { within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { formatWhen } from "../src/lib/time";
import { fakeClock, fixture, until, where, type Doc } from "./environments-helpers";
import { testOverviewButton, testOverviewHas, testOverviewSquash } from "./overview-helpers";
import {
  fakePathsGate,
  fakePathsOn,
  fakePathsProblem,
  fakePathsReply,
  testPathsAt,
  testPathsBusy,
  testPathsDb,
  testPathsLoaded,
  testPathsOpen,
  testPathsPanel,
  testPathsPanelHeading,
  testPathsQueryPanel,
  testPathsReader,
  testPathsRef,
  testPathsRowLink,
  testPathsRows,
  testPathsSetup,
  testPathsUrl,
} from "./paths-helpers";

const api = testPathsSetup();
const squash = testOverviewSquash;
const flat = () => squash(testPathsPanel().textContent ?? "");
const has = (s: string) => expect(flat()).toContain(squash(s));
const lacks = (s: string) => expect(flat()).not.toContain(squash(s));
const see = (s: string) => until(() => has(s), 40_000);
const DETAIL = "/api/v1/analyses/1/paths/detail";
const DENY_AT = testPathsAt("external-private", testPathsDb);
const NOPE = "k8s:apps/Deployment/data/nope";
const GENERIC = "Could not load the gate chain.";
const SENTENCE = "external-private cannot reach db on tcp/0-65535";
const chainList = () => testPathsPanel().querySelector("ol");
const panelBusy = () => testPathsPanel().querySelector('[aria-busy="true"], [class*="skel"]');
const retry = () => within(testPathsPanel()).queryByRole("button", { name: "Retry" });
const detail = (reply: () => Response | Promise<Response>) => fakePathsOn(DETAIL, reply);
const noRows = () => fakePathsOn("/api/v1/analyses/1/paths", () => fakePathsReply({ items: [] }));

describe("while the detail loads", () => {
  it("shows the verdict and base sentence from the row, a skeleton chain, then the cause", async () => {
    const gate = fakePathsGate();
    api.server.use(
      detail(async () => {
        await gate.wait;
        return fakePathsReply(fixture("detail-1-deny"));
      }),
    );
    testPathsOpen(DENY_AT);
    // Not testPathsLoaded: the panel's own skeleton stays while the detail is held.
    await until(() => expect(testPathsRows()).toHaveLength(64));
    await see(SENTENCE + ".");
    has("Deny");
    lacks("ingress policies");
    expect(panelBusy()).not.toBeNull();
    expect(chainList()).toBeNull();
    gate.open();
    await see(SENTENCE + ": db's ingress policies have no rule that allows it.");
    expect(chainList()).not.toBeNull();
    expect(panelBusy()).toBeNull();
  });

  it("does the same in the slow scenario", async () => {
    api.use("slow");
    const u = userEvent.setup();
    testPathsOpen("/e/cluster-namespaces/paths");
    await testPathsLoaded(64);
    await u.click(testPathsRowLink(testPathsRef("external-private", testPathsDb)));
    has(SENTENCE + ".");
    expect(panelBusy()).not.toBeNull();
    await see("db's ingress policies have no rule that allows it.");
  });
});

type Case = { name: string; reply: () => Response; line: string; retries: boolean };
const CASES: Case[] = [
  {
    name: "410 explain-unavailable",
    reply: () => fakePathsProblem(410, "explain-unavailable"),
    line: "The gate chain can no longer be computed for this analysis.",
    retries: false,
  },
  {
    name: "404 analysis-not-found",
    reply: () => fakePathsProblem(404, "analysis-not-found"),
    line: "This analysis is no longer available.",
    retries: false,
  },
  {
    name: "503 explain-timeout",
    reply: () => fakePathsProblem(503, "explain-timeout"),
    line: "Computing the gate chain took too long.",
    retries: true,
  },
  { name: "400", reply: () => fakePathsProblem(400, "invalid-parameter"), line: GENERIC, retries: true },
  { name: "409", reply: () => fakePathsProblem(409, "analysis-failed"), line: GENERIC, retries: true },
  { name: "500", reply: () => fakePathsProblem(500, "internal-error"), line: GENERIC, retries: true },
  { name: "unreachable", reply: () => Response.error(), line: GENERIC, retries: true },
];

describe.each(CASES)("chain error $name", ({ reply, line, retries, name }) => {
  it.each([true, false])("with a loaded row: %s", async (row) => {
    api.server.use(detail(reply), ...(row ? [] : [noRows()]));
    testPathsOpen(DENY_AT);
    await see(line);
    testPathsPanelHeading("external-private → db");
    expect(chainList()).toBeNull();
    expect(retry() !== null).toBe(retries);
    if (name === "410 explain-unavailable") {
      if (row) await see(line + " The verdict still holds.");
      else lacks("The verdict still holds.");
    }
  });
});

describe("scenario errors", () => {
  it.each([
    ["explain-unavailable", "The gate chain can no longer be computed for this analysis. The verdict still holds."],
    ["explain-timeout", "Computing the gate chain took too long."],
    ["detail-error", GENERIC],
  ])("%s", async (scenario, line) => {
    api.use(scenario);
    testPathsOpen(DENY_AT);
    await see(line);
  });
});

describe("Retry", () => {
  it.each([
    ["503", 503, "explain-timeout", "Computing the gate chain took too long."],
    ["500", 500, "internal-error", GENERIC],
  ])("after a %s repeats only the detail, without a skeleton, and shows the chain", async (_t, status, code, line) => {
    const gate = fakePathsGate();
    let retrying = false;
    api.server.use(
      detail(async () => {
        if (!retrying) return fakePathsProblem(status, code);
        await gate.wait;
        return fakePathsReply(fixture("detail-1-deny"));
      }),
    );
    const u = userEvent.setup();
    testPathsOpen(DENY_AT);
    await testPathsLoaded(64);
    await see(line);
    const before = api.log.length;
    const details = api.details().length;
    retrying = true;
    await u.click(retry()!);
    await until(() => expect(api.details()).toHaveLength(details + 1));
    expect(api.log.length).toBe(before + 1);
    expect(panelBusy()).toBeNull();
    expect(testPathsBusy()).toBeNull();
    has(line);
    gate.open();
    await until(() => expect(chainList()).not.toBeNull());
    lacks(line);
  });
});

describe("a path that is not there", () => {
  const notFound =
    "This path is not in the current analysis. The link may be from an older analysis, or the port range changed.";

  it("offers the list of the paths that are", async () => {
    const u = userEvent.setup();
    testPathsOpen(testPathsAt(testPathsReader, "internet", "tcp/1"));
    await see(notFound);
    testPathsPanelHeading("reader → internet");
    expect(testPathsPanel().querySelector("dl")).toBeNull();
    expect(chainList()).toBeNull();
    expect(within(testPathsPanel()).queryByRole("heading", { level: 3 })).toBeNull();
    await u.click(within(testPathsPanel()).getByRole("link", { name: "Show paths from reader to internet on tcp/1" }));
    expect(testPathsQueryPanel()).toBeNull();
    const q = testPathsUrl(where()).searchParams;
    expect([...q.keys()].sort()).toEqual(["destination", "ports", "source"]);
    await testPathsLoaded(1);
  });

  it("names the end that is missing", async () => {
    testPathsOpen(testPathsAt(NOPE, "internet", "tcp/80"));
    await see(`${NOPE} is not in the current analysis.`);
    lacks("internet is not in the current analysis.");
    expect(within(testPathsPanel()).getByRole("link", { name: "See what was read on Overview" })).toHaveAttribute(
      "href",
      "/e/cluster-namespaces",
    );
    expect(chainList()).toBeNull();
  });

  it("falls back to the generic error when no end is missing", async () => {
    api.server.use(detail(() => fakePathsProblem(404, "endpoint-not-found")));
    testPathsOpen(DENY_AT);
    await see(GENERIC);
  });

  it("says a kept path is missing in the environment switched to", async () => {
    api.use("mixed");
    const u = userEvent.setup();
    testPathsOpen(DENY_AT);
    await see("db's ingress policies have no rule that allows it.");
    const button = testOverviewButton("Environment cluster-namespaces");
    await u.click(button);
    const menu = () => document.getElementById(button.getAttribute("aria-controls") ?? "")!;
    await u.click(await until(() => within(menu()).getByRole("link", { name: /^kinds/ })));
    expect(testPathsUrl(where()).pathname).toBe("/e/kinds/paths");
    await see(`${testPathsDb} is not in the current analysis.`);
  });
});

describe("a new baseline with a path open", () => {
  const NOTICE = () => "Updated to the analysis from " + formatWhen("2026-12-09T16:20:00Z", new Date());

  it("asks the new analysis and keeps the panel", async () => {
    fakeClock(new Date(2026, 11, 10, 12, 0, 0));
    await api.fresh("new-analysis");
    testPathsOpen(DENY_AT);
    await see("db's ingress policies have no rule that allows it.");
    await until(() => testOverviewHas(NOTICE()), 40_000);
    await until(() => expect(api.details().some((d) => d.startsWith("/api/v1/analyses/4/"))).toBe(true));
    testPathsPanelHeading("external-private → db");
    await see("db's ingress policies have no rule that allows it.");
  });

  it("says when the new analysis has no such path", async () => {
    fakeClock(new Date(2026, 11, 10, 12, 0, 0));
    await api.fresh("new-analysis");
    const gone: Doc = fakePathsOn("/api/v1/analyses/4/paths/detail", () => fakePathsProblem(404, "path-not-found"));
    api.server.use(gone);
    testPathsOpen(DENY_AT);
    await see("This path is not in the current analysis.");
    testOverviewHas(NOTICE());
  });
});
