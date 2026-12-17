import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { fixture, until, where } from "./environments-helpers";
import { testOverviewHas, testOverviewLacks } from "./overview-helpers";
import {
  fakePathsGate,
  fakePathsOn,
  fakePathsProblem,
  fakePathsReply,
  testPathsBusy,
  testPathsButton,
  testPathsCellText,
  testPathsLine,
  testPathsLoaded,
  testPathsOpen,
  testPathsQueryButton,
  testPathsRows,
  testPathsSee,
  testPathsSetup,
  testPathsUrl,
} from "./paths-helpers";

const api = testPathsSetup();
const PAGE = "/e/workloads/paths";
const URL24 = "/api/v1/analyses/24/paths";
const cursorOf = (l: string) => testPathsUrl(l).searchParams.get("cursor");
const page1 = () => fixture("paths-24-page-1");
const page2 = () => fixture("paths-24-page-2");
const loadMore = () => testPathsButton("Load more");

async function open() {
  testPathsOpen(PAGE);
  await testPathsLoaded(200);
}

describe("Load more", () => {
  it("shows the footer on a first page with a next one", async () => {
    api.use("paths-many");
    await open();
    testPathsSee("280 paths");
    testOverviewHas("Showing 200 of 280");
    expect(loadMore()).toBeEnabled();
  });

  it("requests the cursor page, appends it, keeps the URL and focuses the count line", async () => {
    const gate = fakePathsGate();
    api.use("paths-many");
    const next = page1().next;
    api.server.use(
      fakePathsOn(URL24, async (u) => {
        if (!u.searchParams.get("cursor")) return fakePathsReply(page1());
        await gate.wait;
        return fakePathsReply(page2());
      }),
    );
    const u = userEvent.setup();
    await open();
    await u.click(loadMore());
    await until(() => testOverviewHas("Loading…"));
    expect(testPathsRows()).toHaveLength(200);
    gate.open();
    await testPathsLoaded(280);
    expect(api.lists()).toHaveLength(2);
    expect(cursorOf(api.lists()[1]!)).toBe(next);
    expect(where()).toBe(PAGE);
    expect(testPathsQueryButton("Load more")).toBeNull();
    expect(testOverviewLacks("Showing 200 of 280")).toBe(true);
    await until(() => {
      const line = testPathsSee("280 paths");
      expect(document.activeElement?.contains(line)).toBe(true);
      expect(document.activeElement).toHaveAttribute("tabindex", "-1");
    });
  });

  it("shows the Why texts of the workload paths", async () => {
    api.use("paths-many");
    const u = userEvent.setup();
    await open();
    await u.click(loadMore());
    const rows = await testPathsLoaded(280);
    const whys = new Set(rows.map((r) => testPathsCellText(r, 4)));
    expect([...whys].sort()).toEqual(
      ["", "Podusesthehostnetwork", "Podusesthehostnetwork+1", "Podwithoutacontroller"].sort(),
    );
  });

  it("keeps the rows when the next page fails and retries the same page", async () => {
    api.use("paths-next-error");
    const u = userEvent.setup();
    await open();
    await u.click(loadMore());
    await until(() => testOverviewHas("Could not load more paths."));
    expect(testPathsRows()).toHaveLength(200);
    expect(testOverviewLacks("Could not load paths.")).toBe(true);
    const before = api.lists().length;
    const failed = api.lists()[before - 1]!;
    await u.click(testPathsButton("Retry"));
    await until(() => expect(api.lists().length).toBeGreaterThan(before));
    expect(api.lists()[before]).toBe(failed);
    expect(testPathsRows()).toHaveLength(200);
  });

  it("appends the page when the retry succeeds", async () => {
    let ok = false;
    api.use("paths-many");
    api.server.use(
      fakePathsOn(URL24, (u) => {
        if (!u.searchParams.get("cursor")) return fakePathsReply(page1());
        return ok ? fakePathsReply(page2()) : fakePathsProblem(500, "internal-error");
      }),
    );
    const u = userEvent.setup();
    await open();
    await u.click(loadMore());
    await until(() => testOverviewHas("Could not load more paths."));
    ok = true;
    await u.click(testPathsButton("Retry"));
    await testPathsLoaded(280);
    expect(testOverviewLacks("Could not load more paths.")).toBe(true);
    expect(testPathsBusy()).toBeNull();
  });

  it("says loaded, without a bar, when the count is not exact and more pages exist", async () => {
    api.use("paths-many");
    api.server.use(fakePathsOn(URL24, () => fakePathsReply(page1())));
    testPathsOpen(PAGE + "?ports=tcp%2F80");
    await testPathsLoaded(200);
    testPathsSee("200 paths loaded · more available");
    expect(testPathsLine("200 paths loaded")).not.toBeNull();
    expect(screen.queryByRole("img", { name: /^Paths:/ })).toBeNull();
  });

  it("counts the loaded rows when not exact and there is no next page", async () => {
    api.use("paths-many");
    api.server.use(fakePathsOn(URL24, () => fakePathsReply({ items: page1().items.slice(0, 38) })));
    testPathsOpen(PAGE + "?ports=tcp%2F80");
    await testPathsLoaded(38);
    testPathsSee("38 paths");
    expect(screen.queryByRole("img", { name: /^Paths:/ })).toBeNull();
    expect(testPathsQueryButton("Load more")).toBeNull();
  });
});
