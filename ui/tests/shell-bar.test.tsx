import "@testing-library/jest-dom/vitest";
import { act, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { nav, renderPage, until, where } from "./environments-helpers";
import { testOverviewButton, testOverviewH1, testOverviewQueryButton, testOverviewSetup } from "./overview-helpers";

testOverviewSetup();

const brand = () => screen.getByRole("link", { name: "Suiro, all environments" });
const pages = () => screen.getByRole("navigation", { name: "Pages" });
const ready = () => until(() => testOverviewH1("Overview"));

function expectCommonBar() {
  expect(brand()).toHaveAttribute("href", "/environments");
  expect(screen.queryByRole("button", { name: "Toggle menu" })).toBeNull();
  expect(testOverviewButton("Environment kinds")).toHaveAttribute("aria-expanded", "false");
  const links = within(pages()).getAllByRole("link");
  expect(links).toHaveLength(2);
  expect(links[0]).toHaveAccessibleName("Overview");
  expect(links[0]).toHaveAttribute("href", "/e/kinds");
  expect(links[0]).toHaveAttribute("aria-current", "page");
  expect(links[1]).toHaveAccessibleName("Paths");
  expect(links[1]).toHaveAttribute("href", "/e/kinds/paths");
  expect(links[1]).not.toHaveAttribute("aria-current");
}

describe("top bar and nav", () => {
  it("shows the brand link, Register, the selector and the Pages nav", async () => {
    renderPage({ path: "/e/kinds" });
    await ready();
    expectCommonBar();
    expect(testOverviewButton("Register an application")).toHaveAttribute("data-register-opener");
  });

  it("renders no control without a defined behaviour", async () => {
    renderPage({ path: "/e/kinds" });
    await ready();
    expect(screen.queryByRole("searchbox")).toBeNull();
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(screen.queryByRole("link", { name: /documentation/i })).toBeNull();
    expect(screen.queryByRole("button", { name: /theme/i })).toBeNull();
  });

  it("hides Register without the permission and keeps the rest", async () => {
    renderPage({ path: "/e/kinds", permissions: { canRegister: false } });
    await ready();
    expect(testOverviewQueryButton("Register an application")).toBeNull();
    expectCommonBar();
  });

  it("Register adds register=details, keeps other parameters, and Back closes it", async () => {
    const u = userEvent.setup();
    renderPage({ path: "/e/kinds?x=1" });
    await ready();
    await u.click(testOverviewButton("Register an application"));
    const url = new URL(where(), "http://x");
    expect(url.pathname).toBe("/e/kinds");
    expect(url.searchParams.get("register")).toBe("details");
    expect(url.searchParams.get("x")).toBe("1");
    await act(async () => nav.go(-1));
    expect(where()).toBe("/e/kinds?x=1");
  });

  it("Register from the plain path gives ?register=details", async () => {
    const u = userEvent.setup();
    renderPage({ path: "/e/kinds" });
    await ready();
    await u.click(testOverviewButton("Register an application"));
    expect(where()).toBe("/e/kinds?register=details");
    await act(async () => nav.go(-1));
    expect(where()).toBe("/e/kinds");
  });

  it("the brand link goes to the Environments page", async () => {
    const u = userEvent.setup();
    renderPage({ path: "/e/kinds" });
    await ready();
    await u.click(brand());
    expect(await screen.findByRole("heading", { level: 1, name: "Environments" })).toBeInTheDocument();
    expect(where()).toBe("/environments");
  });

  it("an unknown sub-path shows Page not found without the shell", async () => {
    renderPage({ path: "/e/kinds/nope" });
    await until(() => testOverviewH1("Page not found"));
    expect(screen.getByRole("link", { name: "All environments" })).toHaveAttribute("href", "/environments");
    expect(screen.queryByRole("link", { name: "Suiro, all environments" })).toBeNull();
    expect(screen.queryByRole("navigation", { name: "Pages" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Environment / })).toBeNull();
  });

  it("tabs through brand, Register, selector, then the Overview nav link", async () => {
    const u = userEvent.setup();
    renderPage({ path: "/e/kinds" });
    await ready();
    const order = [
      brand(),
      testOverviewButton("Register an application"),
      testOverviewButton("Environment kinds"),
      within(pages()).getByRole("link", { name: "Overview" }),
    ];
    for (const el of order) {
      await u.tab();
      expect(document.activeElement).toBe(el);
    }
  });
});
