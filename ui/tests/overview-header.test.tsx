import "@testing-library/jest-dom/vitest";
import { act, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { formatFullTime, formatWhen } from "../src/lib/time";
import {
  advance,
  fakeClock,
  fixture,
  hold,
  nav,
  problem500,
  renderPage,
  row,
  text,
  until,
  waitList,
  where,
  type ReplyFn,
} from "./environments-helpers";
import {
  testOverviewButton,
  testOverviewClick,
  testOverviewH1,
  testOverviewH2,
  testOverviewHas,
  testOverviewProblem,
  testOverviewQueryButton,
  testOverviewQueryH2,
  testOverviewSetup,
} from "./overview-helpers";

const api = testOverviewSetup();
const CARD = "Could not load this analysis.";
const SILENT = "The server did not answer. Try again in a moment.";
const httpLine = (n: number) => `The server returned an error (HTTP ${n}). Try again in a moment.`;
const later = () => fakeClock(new Date(2026, 11, 10, 12, 0, 0));
const layers = (name: string) => screen.getByRole("img", { name });

function timeFor(iso: string): HTMLElement {
  const el = document.querySelector<HTMLElement>(`time[datetime="${iso}"]`);
  if (!el) throw new Error("no <time> for " + iso);
  return el;
}
function noSections() {
  expect(testOverviewQueryH2("What was read")).toBeNull();
  expect(testOverviewQueryH2("Result")).toBeNull();
}

describe("loading", () => {
  it("shows the frame with the name from the URL and no Retry until the list answers", async () => {
    const h = hold();
    api.list = h.reply;
    renderPage({ path: "/e/expectations" });
    await until(() => testOverviewH1("Overview"));
    expect(testOverviewButton("Environment expectations")).toBeInTheDocument();
    expect(screen.getByRole("navigation", { name: "Pages" })).toBeInTheDocument();
    expect(testOverviewH2("What was read")).toBeInTheDocument();
    expect(testOverviewH2("Result")).toBeInTheDocument();
    expect(testOverviewQueryButton("Retry")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByText("Done")).toBeNull();
    expect(api.sourcesCalls()).toBe(0);
    h.release({ body: fixture("environments") });
    await until(() => screen.getByText("Done"));
  });

  it("shows the status from the list while the summary is pending", async () => {
    const h = hold();
    api.analyses.set(2, h.reply);
    renderPage({ path: "/e/expectations" });
    await until(() => screen.getByText("Done"));
    expect(testOverviewH2("What was read")).toBeInTheDocument();
    expect(testOverviewH2("Result")).toBeInTheDocument();
    expect(screen.queryByRole("img", { name: /^Layers/ })).toBeNull();
    expect(screen.queryByRole("img", { name: /^Paths:/ })).toBeNull();
    h.release({ body: fixture("analysis-2") });
    await until(() => layers("Layers: Kubernetes"));
  });
});

describe("list errors", () => {
  it("unreachable: alert, Not loaded, and Retry brings the Overview", async () => {
    api.list = "network";
    const u = userEvent.setup();
    renderPage({ path: "/e/expectations" });
    const alert = await until(() => screen.getByRole("alert"));
    expect(alert).toHaveTextContent(CARD);
    expect(alert).toHaveTextContent(SILENT);
    expect(screen.getByText("Not loaded")).toBeInTheDocument();
    expect(layers("Layers not known")).toBeInTheDocument();
    expect(testOverviewButton("Environment expectations")).toBeInTheDocument();
    noSections();
    expect(api.listCalls()).toBe(3);
    api.setList(fixture("environments"));
    await u.click(testOverviewButton("Retry"));
    await until(() => testOverviewH2("Result"));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByText("Done")).toBeInTheDocument();
  });

  it("HTTP 500: names the status, is not retried, and a later poll recovers", async () => {
    api.list = problem500;
    later();
    renderPage({ path: "/e/expectations" });
    const alert = await until(() => screen.getByRole("alert"), 3000);
    expect(alert).toHaveTextContent(CARD);
    expect(alert).toHaveTextContent(httpLine(500));
    expect(screen.getByText("Not loaded")).toBeInTheDocument();
    expect(api.listCalls()).toBe(1);
    api.setList(fixture("environments"));
    await advance(5200);
    await until(() => testOverviewH2("Result"));
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("names another HTTP status", async () => {
    api.list = text(404);
    renderPage({ path: "/e/expectations" });
    await until(() => testOverviewHas(httpLine(404)));
  });

  it("Retry is ignored while the request is in flight", async () => {
    api.list = problem500;
    later();
    renderPage({ path: "/e/expectations" });
    await until(() => screen.getByRole("alert"), 3000);
    const h = hold();
    api.list = h.reply;
    const n = api.listCalls();
    await testOverviewClick(testOverviewButton("Retry"));
    await advance(100);
    const again = testOverviewQueryButton("Retry");
    if (again) await testOverviewClick(again);
    await advance(100);
    expect(api.listCalls()).toBe(n + 1);
    h.release({ body: fixture("environments") });
  });
});

describe("Retry in flight", () => {
  // Shows the C10 card for a failed list or summary, then holds the retried request.
  const cases = [
    ["list", () => (api.list = problem500), (r: ReplyFn) => (api.list = r), () => api.listCalls(), "Not loaded"],
    [
      "summary",
      () => api.analyses.set(2, problem500),
      (r: ReplyFn) => api.analyses.set(2, r),
      () => api.analysisCalls(2),
      "Done",
    ],
  ] as const;

  async function retryHeld(fail: () => unknown, held: (r: ReplyFn) => unknown) {
    fail();
    later();
    renderPage({ path: "/e/expectations" });
    await until(() => expect(screen.getByRole("alert")).toHaveTextContent("(HTTP 500)"), 3000);
    const h = hold();
    held(h.reply);
    return h;
  }

  it.each(cases)("a second Retry on the %s sends no request", async (_t, fail, held, calls) => {
    const h = await retryHeld(fail, held);
    const n = calls();
    await testOverviewClick(testOverviewButton("Retry"));
    await advance(100);
    expect(calls()).toBe(n + 1);
    await testOverviewClick(testOverviewButton("Retry"));
    await advance(100);
    expect(calls()).toBe(n + 1);
    h.release(problem500);
  });

  it("a second Retry resends no failed query while another retried one is in flight", async () => {
    // D14: baseline and attempt summaries both fail; the attempt fails again fast while the baseline is held.
    api.useList("environments-failed-attempt");
    api.analyses.set(1, problem500);
    api.analyses.set(25, problem500);
    later();
    renderPage({ path: "/e/cluster-namespaces" });
    await until(() => expect(screen.getByRole("alert")).toHaveTextContent("(HTTP 500)"), 3000);
    await until(() => expect(api.analysisCalls(25)).toBeGreaterThanOrEqual(1), 3000);
    const h = hold();
    api.analyses.set(1, h.reply);
    const base = api.analysisCalls(1);
    const attempt = api.analysisCalls(25);
    await testOverviewClick(testOverviewButton("Retry"));
    await advance(200);
    expect(api.analysisCalls(1)).toBe(base + 1);
    expect(api.analysisCalls(25)).toBe(attempt + 1);
    await testOverviewClick(testOverviewButton("Retry"));
    await advance(200);
    expect(api.analysisCalls(1)).toBe(base + 1);
    expect(api.analysisCalls(25)).toBe(attempt + 1);
    h.release(problem500);
  });

  it.each(cases)("the %s error card stays while Retry is pending",async (_t, fail, held, calls, cell) => {
    const h = await retryHeld(fail, held);
    const n = calls();
    await testOverviewClick(testOverviewButton("Retry"));
    await advance(100);
    expect(calls()).toBe(n + 1);
    expect(screen.getByRole("alert")).toHaveTextContent(CARD);
    expect(screen.getByRole("alert")).toHaveTextContent(httpLine(500));
    expect(screen.getByText(cell)).toBeInTheDocument();
    noSections();
    h.release(problem500);
  });
});

describe("header card", () => {
  it("Done with its time and the Kubernetes layer", async () => {
    later();
    renderPage({ path: "/e/expectations" });
    await until(() => layers("Layers: Kubernetes"));
    const at = fixture("environments").items[1].baseline.createdAt;
    expect(screen.getByText("Done")).toBeInTheDocument();
    expect(timeFor(at)).toHaveTextContent(formatWhen(at, new Date()));
    expect(timeFor(at)).toHaveAttribute("title", formatFullTime(at));
  });

  it("Partial with an icon", async () => {
    renderPage({ path: "/e/kinds" });
    const label = await until(() => screen.getByText("Partial"));
    expect(label.parentElement?.querySelector("svg")).not.toBeNull();
  });

  it("failed attempt over a result: Failed, the attempt's time and the result's time", async () => {
    later();
    const list = api.useList("environments-failed-attempt");
    renderPage({ path: "/e/cluster-namespaces" });
    await until(() => screen.getByText("Failed"));
    const { baseline, latestAttempt } = list.items[0];
    expect(timeFor(latestAttempt.createdAt)).toHaveTextContent(formatWhen(latestAttempt.createdAt, new Date()));
    await until(() => testOverviewHas("Result is from " + formatWhen(baseline.createdAt, new Date())));
  });

  it("first analysis failed: Failed, no layers, no Result", async () => {
    api.useList("environments-first-failed");
    api.setAnalysis(1, fixture("analysis-1-failed"));
    renderPage({ path: "/e/cluster-namespaces" });
    await until(() => screen.getByText("Failed"));
    expect(layers("No layers yet")).toBeInTheDocument();
    expect(testOverviewH2("What was read")).toBeInTheDocument();
    expect(testOverviewQueryH2("Result")).toBeNull();
  });

  it("waiting: Reading sources, no layers, no Result, the Progress card and the self-update line", async () => {
    api.useList("environments-no-analysis");
    api.setSources("cluster-namespaces", fixture("sources-cluster-namespaces-connecting"));
    renderPage({ path: "/e/cluster-namespaces" });
    await until(() => screen.getAllByText("Reading sources"));
    await until(() => screen.getByText("Not read yet."));
    expect(layers("No layers yet")).toBeInTheDocument();
    expect(testOverviewQueryH2("Result")).toBeNull();
    expect(testOverviewH2("Progress")).toBeInTheDocument();
    const steps = screen.getByRole("list", { name: "Progress" });
    expect(within(steps).getAllByRole("listitem").map((li) => li.querySelector(".reg-progress-title")?.textContent)).toEqual([
      "Registered",
      "Reading sources",
      "Analyzing",
      "Result",
    ]);
    expect(steps).toHaveTextContent("Suiro is reading the sources listed below.");
    expect(screen.getByText("This page updates by itself.")).toBeInTheDocument();
    expect(api.analysisCalls()).toBe(0);
  });

  it("an unknown baseline status is shown raw with an icon", async () => {
    const list = fixture("environments");
    list.items[1].baseline.status = "no_preview";
    api.setList(list);
    renderPage({ path: "/e/expectations" });
    const label = await until(() => screen.getByText("no_preview"));
    expect(label.parentElement?.querySelector("svg")).not.toBeNull();
    await until(() => testOverviewH2("Result"));
    expect(testOverviewH2("What was read")).toBeInTheDocument();
  });

  it("shows a long name in full", async () => {
    const name = "payments-platform-production-eu-west-1-blue-green";
    api.useList("environments-long-name");
    api.setSources(name, fixture("sources-long-name"));
    renderPage({ path: "/e/" + name });
    await until(() => testOverviewH2("Result"));
    expect(screen.getAllByText(name).length).toBeGreaterThan(0);
  });
});

describe("summary error", () => {
  it("500: alert with the status, the list's status stays, no sections; Retry recovers", async () => {
    api.analyses.set(2, testOverviewProblem("analysis-2a-error", 500));
    const u = userEvent.setup();
    renderPage({ path: "/e/expectations" });
    const alert = await until(() => screen.getByRole("alert"));
    expect(alert).toHaveTextContent(CARD);
    expect(alert).toHaveTextContent("(HTTP 500)");
    expect(screen.getByText("Done")).toBeInTheDocument();
    expect(screen.queryByText("Not loaded")).toBeNull();
    expect(layers("Layers not known")).toBeInTheDocument();
    noSections();
    api.setAnalysis(2, fixture("analysis-2"));
    await u.click(testOverviewButton("Retry"));
    await until(() => testOverviewH2("Result"));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(api.analysisCalls(2)).toBe(2);
  });

  it.each([404, 400])("HTTP %i is named in the alert", async (status) => {
    api.analyses.set(2, text(status));
    renderPage({ path: "/e/expectations" });
    await until(() => expect(screen.getByRole("alert")).toHaveTextContent(`(HTTP ${status})`));
  });

  it("unreachable summary shows the unreachable line", async () => {
    api.analyses.set(2, "network");
    renderPage({ path: "/e/expectations" });
    await until(() => expect(screen.getByRole("alert")).toHaveTextContent(SILENT));
    expect(api.analysisCalls(2)).toBe(3);
  });

  it("an error cached by the Environments page shows at once and is not refetched until Retry", async () => {
    api.analyses.set(2, problem500);
    const u = userEvent.setup();
    renderPage({ path: "/environments" });
    await waitList();
    await until(() => expect(row("expectations")).toHaveTextContent("Could not load"));
    const n = api.analysisCalls(2);
    await u.click(row("expectations").querySelector("a")!);
    await until(() => testOverviewH1("Overview"));
    expect(screen.getByRole("alert")).toHaveTextContent("(HTTP 500)");
    await act(async () => {
      await new Promise((r) => setTimeout(r, 300));
    });
    expect(api.analysisCalls(2)).toBe(n);
    await u.click(testOverviewButton("Retry"));
    await until(() => expect(api.analysisCalls(2)).toBe(n + 1));
  });
});

describe("requests", () => {
  it("fetches an analysis once across Environments and Overview visits", async () => {
    const u = userEvent.setup();
    renderPage({ path: "/environments" });
    await waitList();
    for (let i = 0; i < 2; i++) {
      await u.click(row("cluster-namespaces").querySelector("a")!);
      await until(() => testOverviewH2("Result"));
      expect(where()).toBe("/e/cluster-namespaces");
      await u.click(screen.getByRole("link", { name: "Suiro, all environments" }));
      await waitList();
    }
    await act(async () => nav.go(-1));
    await until(() => testOverviewH2("Result"));
    expect(api.analysisCalls(1)).toBe(1);
  });

  // Opens `back` (with `away` one entry before it), goes to `away` for longer than 5 minutes, then comes back.
  async function leaveAndReturn(back: string, away: string, ready: () => unknown) {
    later();
    renderPage({ entries: ["/e/" + away, "/e/" + back] });
    await until(ready);
    await act(async () => nav.go(-1));
    await until(() => testOverviewButton("Environment " + away));
    await until(() => testOverviewH2("What was read"));
    await advance(6 * 60_000);
    await act(async () => nav.go(1));
    await until(() => testOverviewButton("Environment " + back));
    await until(ready);
    await advance(1000);
  }

  it("does not refetch a summary after more than 5 minutes away", async () => {
    await leaveAndReturn("expectations", "kinds", () => testOverviewH2("Result"));
    expect(where()).toBe("/e/expectations");
    expect(screen.getByRole("img", { name: /^Paths:/ })).toBeInTheDocument();
    expect(api.analysisCalls(2)).toBe(1);
  });

  it("does not refetch a failed attempt's summary after more than 5 minutes away", async () => {
    const list = fixture("environments");
    list.items[0] = fixture("environments-failed-attempt").items[0];
    api.setList(list);
    await leaveAndReturn("cluster-namespaces", "kinds", () =>
      testOverviewHas("The analysis did not finish within its time budget."),
    );
    expect(api.analysisCalls(25)).toBe(1);
    expect(api.analysisCalls(1)).toBe(1);
  });

  it("shows a summary error again after more than 5 minutes away without a new request until Retry", async () => {
    api.analyses.set(2, problem500);
    await leaveAndReturn("expectations", "kinds", () =>
      expect(screen.getByRole("alert")).toHaveTextContent("(HTTP 500)"),
    );
    expect(api.analysisCalls(2)).toBe(1);
    api.setAnalysis(2, fixture("analysis-2"));
    await testOverviewClick(testOverviewButton("Retry"));
    await until(() => testOverviewH2("Result"));
    expect(api.analysisCalls(2)).toBe(2);
  });

  it("polls the list every 5 s, fetches the summary once and never a non-failed attempt", async () => {
    later();
    renderPage({ path: "/e/expectations" });
    await until(() => testOverviewH2("Result"));
    const n = api.listCalls();
    for (let i = 0; i < 3; i++) await advance(5100);
    // The phase of the first poll decides whether the window holds three or four.
    expect(api.listCalls()).toBeGreaterThanOrEqual(n + 3);
    expect(api.listCalls()).toBeLessThanOrEqual(n + 4);
    expect(api.analysisCalls(2)).toBe(1);
    expect(api.analysisCalls()).toBe(1);
  });
});
