import "@testing-library/jest-dom/vitest";
import { act, fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { PENDING_REGISTRATIONS_KEY, addPendingRegistration } from "../src/registrations/pending";
import {
  advance,
  fakeClock,
  fixture,
  pend,
  renderPage,
  row,
  rowNames,
  until,
  setupApi,
  waitList,
} from "./environments-helpers";

const api = setupApi();

const ago = (ms: number) => new Date(Date.now() - ms).toISOString();
const MIN = 60_000;
const HINT = "Taking longer than expected. The file may have been rejected; check the server log or the pull request.";
const stored = () => JSON.parse(localStorage.getItem(PENDING_REGISTRATIONS_KEY) ?? "[]") as { environment: string }[];
const filterBtn = (name: string) =>
  within(screen.getByRole("group", { name: "Filter environments" })).getByRole("button", { name });

describe("waiting", () => {
  it("shows a fresh pending registration first, with a link to its status and no Dismiss", async () => {
    pend({ environment: "payments-dev", createdAt: ago(0) });
    renderPage();
    await waitList();
    expect(rowNames()[0]).toBe("payments-dev");
    const li = row("payments-dev");
    expect(within(li).getByText("Waiting for registration")).toBeInTheDocument();
    expect(within(li).getByText("Not in the server list yet")).toBeInTheDocument();
    expect(within(li).getByRole("img", { name: "No layers yet" })).toBeInTheDocument();
    expect(within(li).getByRole("link")).toHaveAttribute("href", "/environments?register=status&environment=payments-dev");
    expect(within(li).queryByRole("button")).toBeNull();
    expect(within(li).queryByText(HINT)).toBeNull();
  });

  it("orders Waiting rows by name above all others", async () => {
    pend({ environment: "b", createdAt: ago(0) }, { environment: "a", createdAt: ago(0) });
    renderPage();
    await waitList();
    expect(rowNames().slice(0, 2)).toEqual(["a", "b"]);
    expect(rowNames()).toHaveLength(5);
  });

  it("after 10 minutes shows the hint and Dismiss", async () => {
    pend({ environment: "late", createdAt: ago(11 * MIN) });
    renderPage();
    await waitList();
    const li = row("late");
    expect(within(li).getByText(HINT)).toBeInTheDocument();
    expect(within(li).getByRole("button", { name: "Dismiss" })).toBeInTheDocument();
  });

  it("the hint appears while the page stays open", async () => {
    fakeClock();
    pend({ environment: "soon", createdAt: ago(9 * MIN) });
    renderPage();
    await waitList();
    expect(within(row("soon")).queryByText(HINT)).toBeNull();
    await advance(90_000);
    expect(within(row("soon")).getByText(HINT)).toBeInTheDocument();
  });

  it("Dismiss removes the row and only its entry from storage", async () => {
    const u = userEvent.setup();
    const keep = { environment: "keep", createdAt: ago(1 * MIN), note: { x: 1 } };
    pend({ environment: "late", createdAt: ago(11 * MIN) }, keep);
    renderPage();
    await waitList();
    await u.click(within(row("late")).getByRole("button", { name: "Dismiss" }));
    expect(rowNames()).not.toContain("late");
    expect(stored()).toEqual([keep]);
  });

  it("a pending name already in the first list shows no Waiting row and is dropped", async () => {
    pend({ environment: "kinds", createdAt: ago(0) });
    renderPage();
    await waitList();
    expect(rowNames().filter((n) => n === "kinds")).toHaveLength(1);
    expect(within(row("kinds")).getByRole("link")).toBeInTheDocument();
    await until(() => expect(stored()).toEqual([]));
  });

  it("a Waiting row turns into a normal row at the same place when the list brings it", async () => {
    fakeClock();
    const without = fixture("environments");
    without.items = without.items.filter((i: { name: string }) => i.name !== "kinds");
    api.setList(without);
    pend({ environment: "kinds", createdAt: ago(0) });
    renderPage();
    await waitList();
    expect(rowNames()[0]).toBe("kinds");
    expect(within(row("kinds")).getByRole("link")).toHaveAttribute("href", "/environments?register=status&environment=kinds");
    api.setList(fixture("environments"));
    await advance(5200);
    await until(() => within(row("kinds")).getByText("Partial"));
    expect(rowNames()[0]).toBe("kinds");
    expect(within(row("kinds")).getByRole("link")).toHaveAttribute("href", "/e/kinds");
    expect(stored().map((e) => e.environment)).not.toContain("kinds");
  });

  it("the Waiting filter shows only Waiting rows; Needs attention excludes them; search matches them", async () => {
    const u = userEvent.setup();
    pend({ environment: "payments-dev", createdAt: ago(0) });
    renderPage();
    await waitList();
    await u.click(filterBtn("Waiting"));
    expect(rowNames()).toEqual(["payments-dev"]);
    await u.click(filterBtn("Needs attention"));
    expect(rowNames()).not.toContain("payments-dev");
    await u.click(filterBtn("All"));
    await u.type(screen.getByRole("textbox", { name: "Search environments" }), "payments");
    expect(rowNames()).toEqual(["payments-dev"]);
  });

  it("a registration added while the page is open appears first without a request", async () => {
    // Fake timers keep polls from firing while requests are counted.
    fakeClock();
    renderPage();
    await waitList();
    const n = api.log.length;
    act(() => addPendingRegistration({ environment: "fresh", createdAt: ago(0) }));
    await until(() => expect(rowNames()[0]).toBe("fresh"));
    expect(api.log.length).toBe(n);
  });

  it("a storage event from another tab adds its entry", async () => {
    renderPage();
    await waitList();
    localStorage.setItem(PENDING_REGISTRATIONS_KEY, JSON.stringify([{ environment: "elsewhere", createdAt: ago(0) }]));
    act(() => {
      fireEvent(window, new StorageEvent("storage", { key: PENDING_REGISTRATIONS_KEY }));
    });
    await until(() => expect(rowNames()[0]).toBe("elsewhere"));
  });

  it("an unreachable list drops nothing", async () => {
    fakeClock();
    api.list = "network";
    pend({ environment: "kinds", createdAt: ago(0) });
    renderPage();
    await advance(10_000);
    expect(stored().map((e) => e.environment)).toEqual(["kinds"]);
  });
});
