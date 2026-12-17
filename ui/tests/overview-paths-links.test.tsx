import "@testing-library/jest-dom/vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { withFilter } from "../src/lib/path-filter";
import { fixture, listEl, until, where } from "./environments-helpers";
import { testOverviewHas, testOverviewSection } from "./overview-helpers";
import {
  fakePathsOn,
  fakePathsReply,
  testPathsLoaded,
  testPathsOpen,
  testPathsSetup,
} from "./paths-helpers";

const api = testPathsSetup();
const ENV = "/e/cluster-namespaces";
const view = () => screen.queryByRole("link", { name: "View paths" });

async function overview(path = ENV) {
  testPathsOpen(path);
  await until(() => testOverviewHas("Findings", testOverviewSection("Result")));
}

describe("Overview links to Paths", () => {
  it("has View paths, which opens the list", async () => {
    const u = userEvent.setup();
    await overview();
    expect(view()).toHaveAttribute("href", ENV + "/paths");
    await u.click(view()!);
    expect(where()).toBe(ENV + "/paths");
    await testPathsLoaded(64);
  });

  it("links the legend by verdict, with the same merge the page uses", async () => {
    const u = userEvent.setup();
    await overview();
    for (const [name, verdict] of [["56 allow", "allow"], ["6 deny", "deny"], ["2 unknown", "unknown"]] as const) {
      const link = screen.getByRole("link", { name });
      const want = withFilter(new URLSearchParams(), { verdict: [verdict] }).toString();
      expect(link).toHaveAttribute("href", `${ENV}/paths?${want}`);
      expect(link.closest('[aria-hidden="true"]')).toBeNull();
    }
    expect(screen.queryByRole("link", { name: "0 placement" })).toBeNull();
    await u.click(screen.getByRole("link", { name: "56 allow" }));
    expect(where()).toBe(ENV + "/paths?verdict=allow");
  });

  it("has no link with No paths", async () => {
    api.server.use(fakePathsOn("/api/v1/analyses/3", () => fakePathsReply(fixture("analysis-3-no-paths"))));
    await overview("/e/kinds");
    testOverviewHas("No paths", testOverviewSection("Result"));
    expect(view()).toBeNull();
    expect(screen.queryByRole("link", { name: /allow$/ })).toBeNull();
  });

  it("leaves the Environments rows' legend hidden and link-free", async () => {
    testPathsOpen("/environments");
    await until(() => expect(within(listEl()).getAllByRole("img", { name: /^Paths:/ }).length).toBeGreaterThan(0));
    const list = listEl();
    expect(within(list).queryByRole("link", { name: /allow$|deny$|unknown$|placement$/ })).toBeNull();
    for (const link of within(list).getAllByRole("link")) expect(link.getAttribute("href")).not.toContain("/paths");
  });
});
