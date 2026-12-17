import "@testing-library/jest-dom/vitest";
import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { nav, until, where } from "./environments-helpers";
import { testOverviewHas, testOverviewLacks } from "./overview-helpers";
import {
  fakePathsFiltering,
  testPathsButton,
  testPathsLoaded,
  testPathsNS4,
  testPathsOpen,
  testPathsQuery,
  testPathsQueryButton,
  testPathsSetup,
} from "./paths-helpers";

const api = testPathsSetup();
const PAGE = "/e/cluster-namespaces/paths";
const legend = (name: string) => screen.getByRole("link", { name });
const go = async (delta: number) => act(async () => nav.go(delta));

async function open(path = PAGE, rows = 64) {
  api.server.use(fakePathsFiltering());
  testPathsOpen(path);
  await testPathsLoaded(rows);
  return userEvent.setup();
}

describe("filters in the address", () => {
  it("pushes each write, and Back and Forward show cached rows without a request", async () => {
    const u = await open();
    await u.click(legend("6 deny"));
    expect(where()).toBe(PAGE + "?verdict=deny");
    await testPathsLoaded(6);
    expect(legend("6 deny")).toHaveAttribute("aria-current", "true");
    await u.click(legend("2 unknown"));
    await testPathsLoaded(8);
    const made = api.lists().length;
    expect(made).toBe(3);
    await go(-1);
    expect(where()).toBe(PAGE + "?verdict=deny");
    await testPathsLoaded(6);
    await go(-1);
    expect(where()).toBe(PAGE);
    await testPathsLoaded(64);
    await go(1);
    await testPathsLoaded(6);
    expect(api.lists()).toHaveLength(made);
  });

  it("toggles a selected verdict off from the legend", async () => {
    const u = await open(PAGE + "?verdict=deny", 6);
    expect(legend("6 deny")).toHaveAttribute("href", PAGE);
    expect(legend("56 allow").getAttribute("href")).toContain("verdict=deny");
    expect(legend("56 allow").getAttribute("href")).toContain("verdict=allow");
    await u.click(legend("6 deny"));
    expect(where()).toBe(PAGE);
  });

  it("shows the same screen on a direct link", async () => {
    await open(PAGE + "?verdict=deny", 6);
    testOverviewHas("6 of 64 paths");
    testPathsButton("Verdict: Deny");
  });

  it("Clear filters removes the eight keys only", async () => {
    const u = await open(PAGE + "?x=1&verdict=deny&namespace=data&ports=tcp%2F99999", 6);
    await u.click(testPathsButton("Clear filters"));
    expect(where()).toBe(PAGE + "?x=1");
    await testPathsLoaded(64);
    await go(-1);
    expect(where()).toContain("verdict=deny");
  });

  it("notes invalid address values, asks as if unfiltered, and Clear filters removes them", async () => {
    const u = await open(PAGE + "?ports=tcp/99999&verdict=open");
    testOverviewHas("Ignored invalid filters from the address: ports=tcp/99999, verdict=open");
    expect(testPathsQuery(api.lists()[0]!)).toBe("limit=200&" + testPathsNS4);
    await u.click(testPathsButton("Clear filters"));
    expect(where()).toBe(PAGE);
    expect(testOverviewLacks("Ignored")).toBe(true);
    expect(testPathsQueryButton("Clear filters")).toBeNull();
  });

  it("notes a single invalid range", async () => {
    await open(PAGE + "?ports=tcp/5-5");
    testOverviewHas("Ignored an invalid filter from the address: ports=tcp/5-5");
    expect(testPathsQuery(api.lists()[0]!)).toBe("limit=200&" + testPathsNS4);
  });

  it("does not write an invalid typed range to the address", async () => {
    const u = await open();
    await u.type(screen.getByLabelText("Destination port"), "5-5{Enter}");
    testOverviewHas("Not a port: use 5432, udp/53 or tcp/30000-32767.");
    expect(where()).toBe(PAGE);
    await until(() => expect(api.lists()).toHaveLength(1));
  });
});
