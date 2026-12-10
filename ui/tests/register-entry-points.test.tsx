import "@testing-library/jest-dom/vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { fixture, pend, renderPage, row, until, waitList, where } from "./environments-helpers";
import * as h from "./register-helpers";

const api = h.testRegSetup();

const NAME = "Register an application";
const header = () => h.testRegQueryControl(NAME, document.body);

describe("entry points", () => {
  it("the header button is an opener that pushes register=details and keeps filter and q", async () => {
    const u = userEvent.setup();
    renderPage({ path: "/environments?filter=attention&q=k" });
    await waitList();
    expect(header()).toHaveAttribute("data-register-opener");
    await u.click(header()!);
    await h.testRegOpen();
    const params = new URLSearchParams(where().split("?")[1]);
    expect(Object.fromEntries(params)).toEqual({ filter: "attention", q: "k", register: "details" });
    await h.testRegBack();
    await until(() => expect(h.testRegQueryDialog()).toBeNull());
    expect(where()).toBe("/environments?filter=attention&q=k");
  });

  it("the empty state has both links to the details step, marked as openers", async () => {
    api.setList(fixture("environments-empty"));
    renderPage();
    await screen.findByRole("heading", { level: 2, name: "No environments yet" });
    const how = screen.getByRole("link", { name: "How registration works" });
    expect(how.getAttribute("href")).toContain("register=details");
    const links = screen.getAllByRole("link", { name: NAME });
    expect(links.at(-1)!.getAttribute("href")).toContain("register=details");
    expect(links.at(-1)).toHaveAttribute("data-register-opener");
  });

  it("a Waiting row's name links to its status, and the link opens it", async () => {
    const u = userEvent.setup();
    pend({ environment: "payments-dev", createdAt: new Date().toISOString() });
    renderPage();
    await waitList();
    const link = within(row("payments-dev")).getByRole("link");
    expect(link).toHaveAttribute("href", "/environments?register=status&environment=payments-dev");
    expect(link.textContent).toContain("payments-dev");
    await u.click(link);
    await h.testRegOpen();
    expect(h.testRegCurrentStep()).toContain("Status");
    await h.testRegHas("Waiting for the server to list payments-dev.");
  });

  it("tabs through the filters, the register button, the search box, the rows, then Refresh", async () => {
    const u = userEvent.setup();
    renderPage();
    await waitList();
    const seen: string[] = [];
    for (let i = 0; i < 10; i++) {
      await u.tab();
      const el = document.activeElement as HTMLElement;
      if (el.tagName === "INPUT") seen.push("search");
      else if (el.textContent?.trim() === NAME) seen.push(NAME);
      else seen.push(el.getAttribute("href") ?? el.textContent?.trim() ?? "");
    }
    expect(seen).toEqual([
      "All",
      "Needs attention",
      "Failed",
      "Waiting",
      NAME,
      "search",
      "/e/expectations",
      "/e/kinds",
      "/e/cluster-namespaces",
      "Refresh",
    ]);
  });

  it("viewer: no header button and a plain Waiting row", async () => {
    pend({ environment: "payments-dev", createdAt: new Date().toISOString() });
    renderPage({ permissions: { canRegister: false } });
    await waitList();
    expect(header()).toBeNull();
    expect(within(row("payments-dev")).queryByRole("link")).toBeNull();
    expect(document.querySelector("[data-register-opener]")).toBeNull();
  });

  it("viewer: the empty state offers nothing to register with", async () => {
    api.setList(fixture("environments-empty"));
    renderPage({ permissions: { canRegister: false }, path: "/environments?register=details" });
    await screen.findByRole("heading", { level: 2, name: "No environments yet" });
    expect(screen.getByText("Ask a Suiro admin to register an application.")).toBeInTheDocument();
    expect(screen.queryByText(NAME)).toBeNull();
    expect(screen.queryByText("How registration works")).toBeNull();
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});
