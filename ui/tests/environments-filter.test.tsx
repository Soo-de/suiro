import "@testing-library/jest-dom/vitest";
import { fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { fakeClock, fixture, nav, problem500, renderPage, row, rowNames, until, setupApi, waitList, where } from "./environments-helpers";
import { act } from "react";

const api = setupApi();

const btn = (name: string) => within(screen.getByRole("group", { name: "Filter environments" })).getByRole("button", { name });
const box = () => screen.getByRole("textbox", { name: "Search environments" });
const clears = () => screen.getAllByRole("button", { name: "Clear search" });

async function show(opts: Parameters<typeof renderPage>[0] = {}) {
  renderPage(opts);
  await waitList();
}

async function mixed(opts: Parameters<typeof renderPage>[0] = {}) {
  api.setList(fixture("environments-mixed"));
  await show(opts);
}

describe("filter", () => {
  it("Needs attention, Failed and Waiting on the mixed data", async () => {
    const u = userEvent.setup();
    await mixed();
    await u.click(btn("Needs attention"));
    expect(btn("Needs attention")).toHaveAttribute("aria-pressed", "true");
    expect(rowNames()).toEqual(["expectations", "kinds", "np-invalid"]);
    await u.click(btn("Failed"));
    expect(rowNames()).toEqual(["np-invalid"]);
    await u.click(btn("Waiting"));
    expect(screen.getByText("No registrations waiting.")).toBeInTheDocument();
    await u.click(screen.getByRole("button", { name: "Show all" }));
    expect(btn("All")).toHaveAttribute("aria-pressed", "true");
    expect(rowNames()).toHaveLength(5);
    expect(btn("All")).toHaveFocus();
  });

  it("empty filters say what is missing", async () => {
    const u = userEvent.setup();
    api.setList(fixture("environments-no-analysis"));
    await show();
    await u.click(btn("Needs attention"));
    expect(screen.getByText("No environments need attention.")).toBeInTheDocument();
    await u.click(btn("Failed"));
    expect(screen.getByText("No failed environments.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Show all" })).toBeInTheDocument();
  });

  it("a failed attempt counts under Failed and Needs attention", async () => {
    const u = userEvent.setup();
    api.setList(fixture("environments-failed-attempt"));
    await show();
    await u.click(btn("Failed"));
    expect(rowNames()).toEqual(["cluster-namespaces"]);
    await u.click(btn("Needs attention"));
    expect(rowNames()).toEqual(["cluster-namespaces"]);
  });

  it("a Done row whose summary is missing is not Needs attention", async () => {
    const u = userEvent.setup();
    api.setAnalysisReply(2, problem500);
    renderPage();
    await waitList();
    await until(() => within(row("expectations")).getByText("Could not load"));
    await u.click(btn("Needs attention"));
    expect(rowNames()).toEqual(["kinds"]);
  });

  it("writes ?filter and removes it for All; back restores the previous filter", async () => {
    const u = userEvent.setup();
    await show({ entries: ["/start", "/environments"] });
    await u.click(btn("Needs attention"));
    expect(where()).toBe("/environments?filter=attention");
    await u.click(btn("Failed"));
    expect(where()).toBe("/environments?filter=failed");
    await u.click(btn("Waiting"));
    expect(where()).toBe("/environments?filter=waiting");
    await act(async () => nav.go(-1));
    expect(btn("Failed")).toHaveAttribute("aria-pressed", "true");
    await u.click(btn("All"));
    expect(where()).toBe("/environments");
  });

  it("honours ?filter=failed on load and treats an unknown value as All, leaving the URL", async () => {
    api.setList(fixture("environments-mixed"));
    renderPage({ path: "/environments?filter=failed" });
    await waitList();
    expect(btn("Failed")).toHaveAttribute("aria-pressed", "true");
    expect(rowNames()).toEqual(["np-invalid"]);
  });

  it("?filter=bogus means All", async () => {
    await show({ path: "/environments?filter=bogus" });
    expect(btn("All")).toHaveAttribute("aria-pressed", "true");
    expect(where()).toBe("/environments?filter=bogus");
    expect(rowNames()).toHaveLength(3);
  });

  it("keeps other query parameters", async () => {
    const u = userEvent.setup();
    await show({ path: "/environments?scenario=x" });
    await u.click(btn("Failed"));
    expect(where()).toContain("scenario=x");
    await u.type(box(), "k");
    expect(where()).toContain("scenario=x");
    expect(where()).toContain("filter=failed");
    expect(where()).toContain("q=k");
  });

  // Request-counting tests run on fake timers so that no poll can fire while they count.
  it("sends no request when a filter changes", async () => {
    fakeClock();
    await show();
    const before = api.log.length;
    for (const name of ["Failed", "Needs attention", "All"]) {
      await act(async () => {
        fireEvent.click(btn(name));
      });
    }
    expect(btn("All")).toHaveAttribute("aria-pressed", "true");
    expect(api.log.length).toBe(before);
  });
});

describe("search", () => {
  it.each(["KIN", "  kin "])("matches %j case-insensitively on the trimmed text", async (q) => {
    const u = userEvent.setup();
    await show();
    await u.type(box(), q);
    expect(rowNames()).toEqual(["kinds"]);
  });

  it("replaces history entries while typing", async () => {
    const u = userEvent.setup();
    await show({ entries: ["/start", "/environments"] });
    await u.type(box(), "kin");
    expect(where()).toBe("/environments?q=kin");
    await act(async () => nav.go(-1));
    expect(where()).toBe("/start");
  });

  it("no match: message, hint and a Clear search that restores all rows with focus in the box", async () => {
    const u = userEvent.setup();
    await show();
    await u.type(box(), "payments");
    expect(screen.getByText("No environment matches “payments”.")).toBeInTheDocument();
    expect(screen.getByText("Search looks at environment names.")).toBeInTheDocument();
    const buttons = clears();
    await u.click(buttons[buttons.length - 1]!);
    expect(rowNames()).toHaveLength(3);
    expect(box()).toHaveValue("");
    expect(box()).toHaveFocus();
  });

  it("the clear icon shows only with text and clears the box", async () => {
    const u = userEvent.setup();
    await show();
    expect(screen.queryByRole("button", { name: "Clear search" })).toBeNull();
    await u.type(box(), "kin");
    await u.click(clears()[0]!);
    expect(box()).toHaveValue("");
    expect(rowNames()).toHaveLength(3);
    expect(screen.queryByRole("button", { name: "Clear search" })).toBeNull();
  });

  it("Escape clears the box and keeps focus there", async () => {
    const u = userEvent.setup();
    await show();
    await u.type(box(), "kin");
    await u.keyboard("{Escape}");
    expect(box()).toHaveValue("");
    expect(box()).toHaveFocus();
    expect(rowNames()).toHaveLength(3);
  });

  it("with a filter on, no match offers Clear search and Show all", async () => {
    const u = userEvent.setup();
    await mixed();
    await u.click(btn("Failed"));
    await u.type(box(), "kin");
    expect(screen.getByText("No environment matches “kin”.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Show all" })).toBeInTheDocument();
    expect(clears().length).toBeGreaterThan(0);
  });

  it("opens with ?q= applied", async () => {
    await show({ path: "/environments?q=exp" });
    expect(box()).toHaveValue("exp");
    expect(rowNames()).toEqual(["expectations"]);
  });

  it("sends no request", async () => {
    fakeClock();
    await show();
    const before = api.log.length;
    for (const value of ["k", "ki", "kin"]) {
      await act(async () => {
        fireEvent.change(box(), { target: { value } });
      });
    }
    expect(rowNames()).toEqual(["kinds"]);
    await act(async () => {
      fireEvent.keyDown(box(), { key: "Escape" });
    });
    expect(api.log.length).toBe(before);
  });
});
