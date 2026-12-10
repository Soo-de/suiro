import "@testing-library/jest-dom/vitest";
import { act, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { advance, fakeClock, fixture, hold, pend, renderPage, row, rowNames, until, setupApi, waitList, where } from "./environments-helpers";

const api = setupApi();

const filterBtn = (name: string) =>
  within(screen.getByRole("group", { name: "Filter environments" })).getByRole("button", { name });
const link = (name: string) => within(row(name)).getByRole("link");

function describeFocus(): string {
  const el = document.activeElement as HTMLElement | null;
  if (!el || el === document.body) return "body";
  if (el.tagName === "A") return el.getAttribute("href") ?? "a";
  if (el.tagName === "INPUT") return "search";
  return (el.textContent ?? "").trim();
}

describe("keyboard", () => {
  it("tabs through the filters, the search box, the row links in order, then Refresh", async () => {
    const u = userEvent.setup();
    renderPage();
    await waitList();
    const seen: string[] = [];
    for (let i = 0; i < 10; i++) {
      await u.tab();
      seen.push(describeFocus());
    }
    expect(seen).toEqual([
      "All",
      "Needs attention",
      "Failed",
      "Waiting",
      "Register an application",
      "search",
      "/e/expectations",
      "/e/kinds",
      "/e/cluster-namespaces",
      "Refresh",
    ]);
  });

  it("Enter on a focused row opens the environment", async () => {
    const u = userEvent.setup();
    renderPage();
    await waitList();
    act(() => link("kinds").focus());
    await u.keyboard("{Enter}");
    expect(await screen.findByRole("heading", { level: 1, name: "Overview" })).toBeInTheDocument();
    expect(where()).toBe("/e/kinds");
  });

  it("Space on a filter button presses it", async () => {
    const u = userEvent.setup();
    renderPage();
    await waitList();
    act(() => filterBtn("Failed").focus());
    await u.keyboard(" ");
    expect(filterBtn("Failed")).toHaveAttribute("aria-pressed", "true");
  });

  it("a focused row removed by a poll hands focus to the next row", async () => {
    fakeClock();
    renderPage();
    await waitList();
    act(() => link("kinds").focus());
    const list = fixture("environments");
    list.items = list.items.filter((i: { name: string }) => i.name !== "kinds");
    api.setList(list);
    await advance(5200);
    await until(() => expect(rowNames()).toEqual(["expectations", "cluster-namespaces"]));
    expect(link("cluster-namespaces")).toHaveFocus();
  });

  it("when the last row is removed, focus goes to the previous one", async () => {
    fakeClock();
    renderPage();
    await waitList();
    expect(rowNames().at(-1)).toBe("cluster-namespaces");
    act(() => link("cluster-namespaces").focus());
    const list = fixture("environments");
    list.items = list.items.filter((i: { name: string }) => i.name !== "cluster-namespaces");
    api.setList(list);
    await advance(5200);
    await until(() => expect(rowNames()).toEqual(["expectations", "kinds"]));
    expect(link("kinds")).toHaveFocus();
  });

  it("a focused Dismiss hands focus to the next focusable element in the list", async () => {
    const u = userEvent.setup();
    pend({ environment: "late", createdAt: new Date(Date.now() - 11 * 60_000).toISOString() });
    renderPage();
    await waitList();
    const dismiss = within(row("late")).getByRole("button", { name: "Dismiss" });
    act(() => dismiss.focus());
    await u.keyboard("{Enter}");
    expect(rowNames()).not.toContain("late");
    expect(link(rowNames()[0]!)).toHaveFocus();
  });

  it("skeleton rows contain nothing focusable", async () => {
    const h = hold();
    api.list = h.reply;
    renderPage();
    const busy = await until(() => {
      const el = document.querySelector('[aria-busy="true"]');
      if (!el) throw new Error("not busy yet");
      return el;
    });
    expect(busy.querySelectorAll('a, button, input, select, textarea, [tabindex]:not([tabindex="-1"])')).toHaveLength(0);
    h.release({ body: fixture("environments") });
  });
});
