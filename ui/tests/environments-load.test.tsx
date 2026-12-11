import "@testing-library/jest-dom/vitest";
import { act, fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { formatClock, formatWhen } from "../src/lib/time";
import {
  advance,
  cellText,
  fakeClock,
  fixture,
  flat,
  hold,
  nav,
  problem500,
  queryCellText,
  renderPage,
  row,
  rowNames,
  setVisibility,
  stripEl,
  text,
  until,
  setupApi,
  waitList,
  where,
  type Doc,
} from "./environments-helpers";

const api = setupApi();

// userEvent waits on timers that fake time never fires, so clicks under fake timers go through fireEvent.
const ue = () => ({
  click: async (el: Element) => {
    await act(async () => {
      fireEvent.click(el);
    });
  },
});
const busy = () => document.querySelector('[aria-busy="true"]');
const updated = () => screen.queryByText(/^Updated /);
const refreshBtn = () => screen.getByRole("button", { name: "Refresh" });
const pathsImg = (name: string) => within(row(name)).queryByRole("img", { name: /^Paths:/ });

describe("loading", () => {
  it("shows the frame without a list until the list answers", async () => {
    const h = hold();
    api.list = h.reply;
    fakeClock();
    renderPage();
    await advance(500);
    expect(screen.getByRole("heading", { level: 1, name: "Environments" })).toBeInTheDocument();
    const group = screen.getByRole("group", { name: "Filter environments" });
    expect(within(group).getByRole("button", { name: "All" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("textbox", { name: "Search environments" })).toBeInTheDocument();
    expect(busy()).not.toBeNull();
    expect(screen.queryByRole("list", { name: "Environments" })).toBeNull();
    expect(updated()).toBeNull();
    expect(screen.queryByRole("button", { name: "Refresh" })).toBeNull();
    h.release({ body: fixture("environments") });
    await waitList();
    expect(busy()).toBeNull();
  });

  it("holds the list back until every summary settled, or 3 s after the list answered", async () => {
    const h = hold();
    api.setAnalysisReply(2, h.reply);
    fakeClock();
    renderPage();
    await advance(1500);
    expect(api.listCalls()).toBe(1);
    expect(screen.queryByRole("list", { name: "Environments" })).toBeNull();
    expect(busy()).not.toBeNull();
    await advance(2000);
    await waitList(500);
    const before = rowNames();
    expect(pathsImg("expectations")).toBeNull();
    expect(queryCellText(row("expectations"), "3 findings")).toBeNull();
    expect(within(row("expectations")).queryByRole("img", { name: /^Layers/ })).toBeNull();
    h.release({ body: fixture("analysis-2") });
    await until(() => cellText(row("expectations"), "3 findings"));
    expect(pathsImg("expectations")).not.toBeNull();
    expect(rowNames()).toEqual(before);
  });

  it("shows the list at once when all summaries settle", async () => {
    fakeClock();
    renderPage();
    await waitList(1500);
    expect(pathsImg("kinds")).not.toBeNull();
  });
});

describe("order", () => {
  it("default: Needs attention first, then the rest, each in server order", async () => {
    renderPage();
    await waitList();
    await until(() => expect(rowNames()).toEqual(["expectations", "kinds", "cluster-namespaces"]));
  });

  it("mixed scenario data", async () => {
    api.setList(fixture("environments-mixed"));
    renderPage();
    await waitList();
    await until(() => expect(rowNames()).toEqual(["expectations", "kinds", "np-invalid", "cluster-namespaces", "svc-mapping"]));
  });

  it("a poll does not re-sort; Refresh does", async () => {
    fakeClock();
    const u = ue();
    renderPage();
    await waitList();
    expect(rowNames()).toEqual(["expectations", "kinds", "cluster-namespaces"]);
    const list = fixture("environments");
    list.items[0].latestAttempt = { id: 25, status: "failed", createdAt: "2026-12-09T16:10:00Z" };
    api.setList(list);
    await advance(5200);
    await until(() => expect(within(row("cluster-namespaces")).getByText("Failed")).toBeInTheDocument());
    expect(rowNames()).toEqual(["expectations", "kinds", "cluster-namespaces"]);
    await u.click(refreshBtn());
    await until(() => expect(rowNames()).toEqual(["cluster-namespaces", "expectations", "kinds"]));
  });

  it("a poll appends a new environment last", async () => {
    fakeClock();
    renderPage();
    await waitList();
    const list = fixture("environments");
    list.items.push({ name: "zeta" });
    api.setList(list);
    await advance(5200);
    await until(() => expect(rowNames()).toEqual(["expectations", "kinds", "cluster-namespaces", "zeta"]));
  });

  it("a poll that drops an environment keeps the others in order", async () => {
    fakeClock();
    renderPage();
    await waitList();
    const list = fixture("environments");
    list.items = list.items.filter((i: { name: string }) => i.name !== "kinds");
    api.setList(list);
    await advance(5200);
    await until(() => expect(rowNames()).toEqual(["expectations", "cluster-namespaces"]));
  });
});

describe("polling", () => {
  it("requests the list every 5 s while visible", async () => {
    fakeClock();
    renderPage();
    await waitList();
    const n = api.listCalls();
    await advance(5200);
    expect(api.listCalls()).toBe(n + 1);
    await advance(5000);
    expect(api.listCalls()).toBe(n + 2);
  });

  it("pauses while hidden and resumes within 5 s when visible", async () => {
    fakeClock();
    renderPage();
    await waitList();
    setVisibility("hidden");
    await advance(1000);
    const n = api.listCalls();
    await advance(30000);
    expect(api.listCalls()).toBe(n);
    setVisibility("visible");
    await advance(5200);
    expect(api.listCalls()).toBeGreaterThan(n);
  });

  it("requests each summary once across 5 polls", async () => {
    fakeClock();
    renderPage();
    await waitList();
    for (let i = 0; i < 5; i++) await advance(5100);
    for (const id of [1, 2, 3]) expect(api.analysisCalls(id)).toBe(1);
  });

  it("a known baseline id needs no new request and shows that summary's values", async () => {
    fakeClock();
    renderPage();
    await waitList();
    const list = fixture("environments");
    list.items[1].baseline = { ...list.items[0].baseline };
    api.setList(list);
    await advance(5200);
    await until(() =>
      expect(pathsImg("expectations")).toHaveAttribute("aria-label", "Paths: 56 allow, 6 deny, 0 placement, 2 unknown"),
    );
    expect(within(row("expectations")).getByText("No open findings")).toBeInTheDocument();
    expect(api.analysisCalls(1)).toBe(1);
  });

  it("a new baseline id updates status and time at once, shows skeletons, then the new values", async () => {
    fakeClock();
    renderPage();
    await waitList();
    const h = hold();
    api.setAnalysisReply(4, h.reply);
    const list = fixture("environments");
    const when = "2026-12-09T08:00:00Z";
    list.items[1].baseline = { id: 4, status: "partial", createdAt: when };
    api.setList(list);
    await advance(5200);
    await until(() => expect(within(row("expectations")).getByText("Partial")).toBeInTheDocument());
    const li = row("expectations");
    expect(flat(li)).toContain("· " + formatWhen(when, new Date()));
    expect(queryCellText(li, "3 findings")).toBeNull();
    expect(pathsImg("expectations")).toBeNull();
    const a = fixture("analysis-2");
    a.id = 4;
    a.findings = a.findings.slice(0, 1);
    h.release({ body: a });
    await until(() => cellText(row("expectations"), "1 finding"));
    expect(pathsImg("expectations")).not.toBeNull();
  });

  it("Updated shows the clock time of the last successful answer and moves on", async () => {
    fakeClock(new Date(2026, 11, 9, 12, 0, 56));
    renderPage();
    await waitList();
    expect(await until(() => screen.getByText(/^Updated /))).toHaveTextContent("Updated " + formatClock(new Date(2026, 11, 9, 12, 0)));
    await advance(5200);
    expect(screen.getByText(/^Updated /)).toHaveTextContent("Updated " + formatClock(new Date(2026, 11, 9, 12, 1)));
  });

  it("Updated across midnight reads the clock time of the new day, never a date", async () => {
    fakeClock(new Date(2026, 11, 9, 23, 59, 50));
    renderPage();
    await waitList();
    expect(await until(() => screen.getByText(/^Updated /))).toHaveTextContent(/^Updated 23:59$/);
    // Polls at about 23:59:55, 00:00:00 and 00:00:05; every footer in between is a plain clock time.
    for (let i = 0; i < 6; i++) {
      await advance(2600);
      expect(screen.getByText(/^Updated /)).toHaveTextContent(/^Updated \d\d:\d\d$/);
    }
    expect(Date.now()).toBeGreaterThanOrEqual(new Date(2026, 11, 10, 0, 0, 5).getTime());
    expect(screen.getByText(/^Updated /)).toHaveTextContent(/^Updated 00:00$/);
  });
});

describe("refresh", () => {
  it("requests the list and only the failed summaries again", async () => {
    api.setAnalysisReply(2, problem500);
    fakeClock();
    const u = ue();
    renderPage();
    await waitList();
    await until(() => within(row("expectations")).getByText("Could not load"));
    const l = api.listCalls();
    api.setAnalysis(2, fixture("analysis-2"));
    await u.click(refreshBtn());
    await until(() => cellText(row("expectations"), "3 findings"));
    expect(api.listCalls()).toBe(l + 1);
    expect(api.analysisCalls(2)).toBe(2);
    expect(api.analysisCalls(1)).toBe(1);
    expect(api.analysisCalls(3)).toBe(1);
  });

  it("a second click while the list request is pending sends nothing", async () => {
    fakeClock();
    const u = ue();
    renderPage();
    await waitList();
    const h = hold();
    api.list = h.reply;
    const n = api.listCalls();
    await u.click(refreshBtn());
    await advance(100);
    await u.click(refreshBtn());
    await advance(100);
    expect(api.listCalls()).toBe(n + 1);
    h.release({ body: fixture("environments") });
  });
});

describe("unreachable", () => {
  it("first load: strip with Retry after the retries, no skeleton left; a later success shows the list", async () => {
    api.list = "network";
    fakeClock();
    renderPage({ clientRetryDelay: true });
    await until(() => stripEl(), 6000);
    expect(stripEl()).toHaveTextContent("Can't reach the Suiro server.");
    expect(stripEl()).not.toHaveTextContent("out of date");
    expect(within(stripEl()).getByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(busy()).toBeNull();
    expect(screen.getByText("The environment list could not be loaded.")).toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "Environments" })).toBeNull();
    api.setList(fixture("environments"));
    await waitList(15000);
    expect(screen.queryByText("The environment list could not be loaded.")).toBeNull();
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("after data: strip says the list may be out of date, rows and Updated unchanged; success removes it", async () => {
    fakeClock();
    renderPage();
    await waitList();
    const names = rowNames();
    const stamp = screen.getByText(/^Updated /).textContent;
    api.list = "network";
    await until(() => stripEl(), 15000);
    expect(stripEl()).toHaveTextContent("Can't reach the Suiro server. The list may be out of date.");
    expect(rowNames()).toEqual(names);
    expect(screen.getByText(/^Updated /).textContent).toBe(stamp);
    api.setList(fixture("environments"));
    await until(() => expect(screen.queryByRole("status")).toBeNull(), 15000);
    expect(rowNames()).toEqual(names);
  });

  it("a 502 text answer is unreachable", async () => {
    api.list = text(502);
    fakeClock();
    renderPage();
    await until(() => stripEl(), 6000);
    expect(stripEl()).toHaveTextContent("Can't reach the Suiro server.");
    expect(stripEl()).not.toHaveTextContent("HTTP");
  });

  it("Retry sends one list request, clears the strip and keeps the order", async () => {
    fakeClock();
    const u = ue();
    renderPage();
    await waitList();
    const order = rowNames();
    api.list = "network";
    await until(() => stripEl(), 15000);
    const moved = fixture("environments");
    moved.items[0].latestAttempt = { id: 25, status: "failed", createdAt: "2026-12-09T16:10:00Z" };
    api.setList(moved);
    const n = api.listCalls();
    await u.click(within(stripEl()).getByRole("button", { name: "Retry" }));
    await until(() => expect(screen.queryByRole("status")).toBeNull());
    expect(api.listCalls()).toBe(n + 1);
    expect(rowNames()).toEqual(order);
  });
});

describe("server error", () => {
  it("first load: HTTP status in the strip, no retry before the next poll", async () => {
    api.list = problem500;
    fakeClock();
    renderPage();
    await until(() => stripEl(), 3000);
    expect(stripEl()).toHaveTextContent("The Suiro server returned an error (HTTP 500).");
    expect(stripEl()).not.toHaveTextContent("out of date");
    await advance(3000);
    expect(api.listCalls()).toBe(1);
    await advance(3000);
    expect(api.listCalls()).toBeGreaterThanOrEqual(2);
  });

  it("after data: adds the out-of-date sentence and keeps the rows", async () => {
    fakeClock();
    renderPage();
    await waitList();
    const names = rowNames();
    api.list = problem500;
    await advance(5200);
    await until(() => stripEl());
    expect(stripEl()).toHaveTextContent("The Suiro server returned an error (HTTP 500). The list may be out of date.");
    expect(rowNames()).toEqual(names);
  });

  it("a 404 text answer names HTTP 404", async () => {
    api.list = text(404);
    fakeClock();
    renderPage();
    await until(() => stripEl(), 3000);
    expect(stripEl()).toHaveTextContent("(HTTP 404)");
  });
});

describe("remount", () => {
  it("coming back from an environment renders the cached list at once", async () => {
    const u = userEvent.setup();
    renderPage();
    await waitList();
    await until(() => expect(rowNames()).toEqual(["expectations", "kinds", "cluster-namespaces"]));
    api.list = hold().reply;
    await u.click(within(row("kinds")).getByRole("link"));
    await screen.findByRole("heading", { level: 1, name: "Overview" });
    expect(where()).toBe("/e/kinds");
    await act(async () => nav.go(-1));
    expect(screen.getByRole("list", { name: "Environments" })).toBeInTheDocument();
    expect(busy()).toBeNull();
  });

  it("with an errored summary: renders at once, keeps Could not load, does not refetch it until Refresh", async () => {
    api.setAnalysisReply(2, problem500);
    const u = userEvent.setup();
    renderPage();
    await waitList();
    await until(() => within(row("expectations")).getByText("Could not load"));
    const failed = api.analysisCalls(2);
    await u.click(within(row("kinds")).getByRole("link"));
    await screen.findByRole("heading", { level: 1, name: "Overview" });
    await act(async () => nav.go(-1));
    expect(screen.getByRole("list", { name: "Environments" })).toBeInTheDocument();
    expect(busy()).toBeNull();
    expect(within(row("expectations")).getByText("Could not load")).toBeInTheDocument();
    await act(async () => {
      await new Promise((r) => setTimeout(r, 300));
    });
    expect(within(row("expectations")).getByText("Could not load")).toBeInTheDocument();
    expect(api.analysisCalls(2)).toBe(failed);
    await u.click(refreshBtn());
    await until(() => expect(api.analysisCalls(2)).toBe(failed + 1));
    await act(async () => {
      await new Promise((r) => setTimeout(r, 300));
    });
    expect(api.analysisCalls(2)).toBe(failed + 1);
  });
});

export type { Doc };
