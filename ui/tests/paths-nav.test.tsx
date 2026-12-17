import "@testing-library/jest-dom/vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { until } from "./environments-helpers";
import { testOverviewButton, testOverviewH1 } from "./overview-helpers";
import { testPathsOpen, testPathsSetup } from "./paths-helpers";

testPathsSetup();

const pages = () => screen.getByRole("navigation", { name: "Pages" });
const link = (name: string) => within(pages()).getByRole("link", { name });

describe("Pages nav", () => {
  it.each([
    ["/e/kinds", "Overview", "Paths"],
    ["/e/kinds/paths", "Paths", "Overview"],
  ])("on %s only %s is current", async (path, current, other) => {
    testPathsOpen(path);
    await until(() => testOverviewH1(current));
    expect(within(pages()).getAllByRole("link")).toHaveLength(2);
    expect(link("Overview")).toHaveAttribute("href", "/e/kinds");
    expect(link("Paths")).toHaveAttribute("href", "/e/kinds/paths");
    expect(link(current)).toHaveAttribute("aria-current", "page");
    expect(link(other)).not.toHaveAttribute("aria-current");
  });

  it("tabs through brand, Register, selector, Overview, Paths", async () => {
    const u = userEvent.setup();
    testPathsOpen("/e/kinds/paths");
    await until(() => testOverviewH1("Paths"));
    const order = [
      screen.getByRole("link", { name: "Suiro, all environments" }),
      testOverviewButton("Register an application"),
      testOverviewButton("Environment kinds"),
      link("Overview"),
      link("Paths"),
    ];
    for (const el of order) {
      await u.tab();
      expect(document.activeElement).toBe(el);
    }
  });

  it("shows Page not found without the shell for another sub-path", async () => {
    testPathsOpen("/e/kinds/nope");
    await until(() => testOverviewH1("Page not found"));
    expect(screen.queryByRole("navigation", { name: "Pages" })).toBeNull();
  });

  it("keeps the Environments row link on Overview", async () => {
    testPathsOpen("/environments");
    const a = await until(() => screen.getByRole("link", { name: /cluster-namespaces/ }));
    expect(a).toHaveAttribute("href", "/e/cluster-namespaces");
  });
});
