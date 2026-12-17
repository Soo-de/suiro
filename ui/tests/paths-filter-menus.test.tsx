import "@testing-library/jest-dom/vitest";
import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { VERDICT_DEFINITION } from "../src/lib/verdict";
import { nav, until, where } from "./environments-helpers";
import { testOverviewHas } from "./overview-helpers";
import {
  fakePathsFiltering,
  testPathsButton,
  testPathsDb,
  testPathsLoaded,
  testPathsMailer,
  testPathsOpen,
  testPathsReader,
  testPathsScratch,
  testPathsSee,
  testPathsSetup,
  testPathsUrl,
} from "./paths-helpers";

const api = testPathsSetup();
const PAGE = "/e/cluster-namespaces/paths";
const search = (name: string) => screen.queryByLabelText(name);
const box = (name: RegExp) => screen.getByRole("checkbox", { name });
const boxes = () => screen.queryAllByRole("checkbox");
const anyLink = () => screen.getByRole("link", { name: "Any" });
/** The path rows are links too; the menu's endpoint items are the titled links outside the table. */
const menuLinks = () =>
  screen.getAllByRole("link").filter((l) => !l.closest('[role="table"], table') && l.querySelector("[title]") !== null);
const keyOf = (l: HTMLElement): string => l.querySelector("[title]")!.getAttribute("title")!.split("\n")[0]!;
const menuKeys = (): string[] => menuLinks().map(keyOf);
const menuItem = (key: string): HTMLElement => {
  const a = menuLinks().find((l) => keyOf(l) === key);
  if (!a) throw new Error("no item " + key);
  return a;
};
const open = async (path = PAGE, rows = 64) => {
  api.server.use(fakePathsFiltering());
  testPathsOpen(path);
  await testPathsLoaded(rows);
  return userEvent.setup();
};
const params = (key: string) => testPathsUrl(where()).searchParams.getAll(key);

describe("namespace menu", () => {
  it("has a search, Any and a checkbox per workload namespace", async () => {
    const u = await open();
    await u.click(testPathsButton("More filters"));
    await u.click(testPathsButton("Namespace (either end): Any"));
    expect(search("Filter namespaces")).not.toBeNull();
    expect(anyLink()).toBeInTheDocument();
    expect(boxes()).toHaveLength(4);
    for (const n of ["analytics", "data", "marketing", "sandbox"]) {
      const c = box(new RegExp("^" + n));
      expect(c).not.toBeChecked();
      let row: HTMLElement = c;
      while (!row.textContent?.includes("workload")) row = row.parentElement!;
      expect(row.textContent?.replace(/\s+/g, "")).toBe(n + "1workload");
    }
  });

  it("ticks with one history entry each and stays open", async () => {
    const u = await open();
    await u.click(testPathsButton("More filters"));
    await u.click(testPathsButton("Namespace (either end): Any"));
    await u.click(box(/^data/));
    expect(where()).toBe(PAGE + "?namespace=data");
    expect(box(/^data/)).toBeChecked();
    await testPathsLoaded(22);
    testPathsSee("22 paths");
    expect(screen.getByRole("img", { name: /^Paths:/ })).toBeInTheDocument();
    await u.click(box(/^marketing/));
    expect(params("namespace")).toEqual(["data", "marketing"]);
    await until(() => testPathsButton("Namespace (either end): data +1"));
    await act(async () => nav.go(-1));
    expect(where()).toBe(PAGE + "?namespace=data");
    await act(async () => nav.go(-1));
    expect(where()).toBe(PAGE);
  });

  it("narrows From and To", async () => {
    const u = await open(PAGE + "?sourceNamespace=analytics", 12);
    await u.click(testPathsButton("To namespace: Any"));
    await u.click(box(/^data/));
    await testPathsLoaded(2);
    testPathsSee("2 paths");
  });

  it("says when no namespace matches", async () => {
    const u = await open();
    await u.click(testPathsButton("More filters"));
    await u.click(testPathsButton("From namespace: Any"));
    await u.type(search("Filter namespaces")!, "zz");
    testOverviewHas("No namespace matches “zz”.");
    expect(boxes()).toHaveLength(0);
  });
});

describe("endpoint menus", () => {
  const NETWORKS = ["external-private", "internet", "link-local"];
  const WORKLOADS = [testPathsReader, testPathsDb, testPathsMailer, testPathsScratch];

  it("offers Any, the networks, then the workloads by namespace and name", async () => {
    const u = await open(PAGE + "?destination=internet", 8);
    await u.click(testPathsButton("Source: Any"));
    expect(search("Filter endpoints")).not.toBeNull();
    expect(anyLink()).toHaveAttribute("aria-current", "true");
    const keys = menuKeys();
    expect(keys.slice(0, 3).sort()).toEqual(NETWORKS);
    expect(keys.slice(3)).toEqual(WORKLOADS);
    testOverviewHas("Not listed? See what was read on Overview");
    expect(screen.getByRole("link", { name: "See what was read on Overview" })).toHaveAttribute(
      "href",
      "/e/cluster-namespaces",
    );
  });

  it("searches name, namespace, kind and key, then writes the choice and focuses the button", async () => {
    const u = await open();
    await u.click(testPathsButton("Source: Any"));
    await u.type(search("Filter endpoints")!, "marketing");
    expect(menuKeys()).toEqual([testPathsMailer]);
    await u.clear(search("Filter endpoints")!);
    await u.type(search("Filter endpoints")!, "link-local");
    expect(menuKeys()).toEqual(["link-local"]);
    await u.clear(search("Filter endpoints")!);
    await u.type(search("Filter endpoints")!, "workload");
    expect(menuKeys()).toEqual(WORKLOADS);
    await u.clear(search("Filter endpoints")!);
    await u.type(search("Filter endpoints")!, "db");
    // "sandbox" contains "db" too.
    expect(menuKeys()).toEqual([testPathsDb, testPathsScratch]);
    await u.click(menuItem(testPathsDb));
    expect(where()).toBe(PAGE + "?source=k8s%3Aapps%2FDeployment%2Fdata%2Fdb");
    expect(search("Filter endpoints")).toBeNull();
    expect(document.activeElement).toBe(testPathsButton("Source: db"));
  });

  it("marks the current endpoint", async () => {
    const u = await open(PAGE + "?destination=internet", 8);
    await u.click(testPathsButton("Destination: internet"));
    expect(menuItem("internet")).toHaveAttribute("aria-current", "true");
    expect(anyLink()).not.toHaveAttribute("aria-current");
  });

  it("filters by either end", async () => {
    const u = await open();
    await u.click(testPathsButton("More filters"));
    await u.click(testPathsButton("Endpoint (either end): Any"));
    await u.click(menuItem("internet"));
    await testPathsLoaded(16);
    testPathsSee("16 paths");
  });

  it("says when no endpoint matches", async () => {
    const u = await open();
    await u.click(testPathsButton("Destination: Any"));
    await u.type(search("Filter endpoints")!, "x-nothing");
    testOverviewHas("No endpoint matches “x-nothing”.");
  });

  it("leaves out an endpoint the reader may not see", async () => {
    api.use("hidden-endpoint");
    testPathsOpen(PAGE);
    await testPathsLoaded(64);
    const u = userEvent.setup();
    await u.click(testPathsButton("Source: Any"));
    expect(anyLink()).toBeInTheDocument();
    expect(menuKeys()).not.toContain("external-private");
    expect(menuKeys()).toContain("internet");
  });
});

describe("verdict menu", () => {
  it("has four checkboxes with their definitions and keeps open while ticking", async () => {
    const u = await open();
    await u.click(testPathsButton("Verdict: Any"));
    expect(boxes()).toHaveLength(4);
    for (const d of Object.values(VERDICT_DEFINITION)) testOverviewHas(d);
    await u.click(box(/^Deny/));
    await testPathsLoaded(6);
    testPathsSee("6 of 64 paths");
    await u.click(box(/^Unknown/));
    await testPathsLoaded(8);
    testPathsSee("8 of 64 paths");
    testPathsButton("Verdict: Deny, Unknown");
    expect(params("verdict").sort()).toEqual(["deny", "unknown"]);
  });
});

describe("popover behaviour", () => {
  it("closes on Escape with focus on its button, and on an outside click", async () => {
    const u = await open();
    const b = testPathsButton("Source: Any");
    await u.click(b);
    expect(b).toHaveAttribute("aria-expanded", "true");
    await u.keyboard("{Escape}");
    expect(search("Filter endpoints")).toBeNull();
    expect(document.activeElement).toBe(b);
    await u.click(b);
    await u.click(screen.getByRole("heading", { level: 1 }));
    expect(search("Filter endpoints")).toBeNull();
    expect(b).toHaveAttribute("aria-expanded", "false");
  });

  it("moves between the search and the items with the arrows", async () => {
    const u = await open();
    await u.click(testPathsButton("Source: Any"));
    act(() => search("Filter endpoints")!.focus());
    await u.keyboard("{ArrowDown}");
    expect(document.activeElement).toBe(anyLink());
    await u.keyboard("{ArrowUp}");
    expect(document.activeElement).toBe(search("Filter endpoints"));
  });

  it("keeps one menu open at a time", async () => {
    const u = await open();
    await u.click(testPathsButton("Source: Any"));
    await u.click(testPathsButton("Destination: Any"));
    expect(screen.getAllByLabelText("Filter endpoints")).toHaveLength(1);
    expect(testPathsButton("Source: Any")).toHaveAttribute("aria-expanded", "false");
    await u.click(testPathsButton("Verdict: Any"));
    expect(search("Filter endpoints")).toBeNull();
    expect(boxes()).toHaveLength(4);
  });

  it("does not close while typing", async () => {
    const u = await open();
    await u.click(testPathsButton("Source: Any"));
    await u.type(search("Filter endpoints")!, "reader zzz");
    expect(search("Filter endpoints")).not.toBeNull();
  });

  it("opens Source and the namespace menus from the left edge only", async () => {
    const u = await open();
    await u.click(testPathsButton("More filters"));
    const starts = async (button: string) => {
      await u.click(testPathsButton(button));
      const start = document.querySelector(".ui-menu-start") !== null;
      await u.keyboard("{Escape}");
      return start;
    };
    expect(await starts("Source: Any")).toBe(true);
    expect(await starts("Namespace (either end): Any")).toBe(true);
    expect(await starts("Verdict: Any")).toBe(false);
  });
});
