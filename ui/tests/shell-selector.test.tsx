import "@testing-library/jest-dom/vitest";
import { act, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it } from "vitest";
import { rememberListOrder } from "../src/lib/list-order";
import { LAST_ENVIRONMENT_KEY } from "../src/shell/last-environment";
import { fixture, hold, nav, problem500, renderPage, until, where } from "./environments-helpers";
import {
  testOverviewButton,
  testOverviewH1,
  testOverviewH2,
  testOverviewHas,
  testOverviewSetup,
  testOverviewSquash,
} from "./overview-helpers";

const api = testOverviewSetup();
// Opening the Environments list in one test must not decide the order in the next.
beforeEach(() => rememberListOrder([]));
const LONG = "payments-platform-production-eu-west-1-blue-green";

const filter = () => screen.getByRole("textbox", { name: "Filter environments" });
const queryFilter = () => screen.queryByRole("textbox", { name: "Filter environments" });
function menu(button: HTMLElement): HTMLElement {
  const el = document.getElementById(button.getAttribute("aria-controls") ?? "");
  if (!el) throw new Error("aria-controls points at nothing");
  return el;
}
const allLinks = (button: HTMLElement) => within(menu(button)).queryAllByRole("link");
const isAll = (a: HTMLElement) => a.textContent?.trim() === "All environments";
const items = (button: HTMLElement) => allLinks(button).filter((a) => !isAll(a));
const hrefs = (button: HTMLElement) => items(button).map((a) => a.getAttribute("href"));
const menuText = (button: HTMLElement) => testOverviewSquash(menu(button).textContent ?? "");

async function open(path = "/e/kinds", name = "Environment kinds") {
  const u = userEvent.setup();
  renderPage({ path });
  const button = await until(() => testOverviewButton(name));
  await u.click(button);
  return { u, button };
}
async function openListed() {
  const o = await open();
  await until(() => expect(items(o.button)).toHaveLength(3));
  return o;
}

function expectClosed(button: HTMLElement) {
  expect(button).toHaveAttribute("aria-expanded", "false");
  expect(queryFilter()).toBeNull();
}

describe("selector", () => {
  it("opens with focus in the filter and lists environments in server order with their status", async () => {
    const { button } = await openListed();
    expect(button).toHaveAttribute("aria-expanded", "true");
    expect(filter()).toHaveFocus();
    expect(screen.queryByRole("menu")).toBeNull();
    expect(hrefs(button)).toEqual(["/e/cluster-namespaces", "/e/expectations", "/e/kinds"]);
    const [a, b, c] = items(button);
    expect(a).toHaveTextContent(/cluster-namespaces.*Done/);
    expect(b).toHaveTextContent(/expectations.*Done/);
    expect(c).toHaveTextContent(/kinds.*Partial/);
    expect(c).toHaveAttribute("aria-current", "page");
    expect(a).not.toHaveAttribute("aria-current");
    expect(b).not.toHaveAttribute("aria-current");
    const links = allLinks(button);
    expect(isAll(links[links.length - 1]!)).toBe(true);
    expect(links[links.length - 1]).toHaveAttribute("href", "/environments");
  });

  it("keeps server order and shows Failed and Reading sources", async () => {
    api.useList("environments-mixed");
    const { button } = await open();
    await until(() => expect(items(button)).toHaveLength(5));
    expect(hrefs(button)).toEqual(
      ["cluster-namespaces", "expectations", "kinds", "np-invalid", "svc-mapping"].map((n) => "/e/" + n),
    );
    expect(items(button)[3]).toHaveTextContent(/np-invalid.*Failed/);
    expect(items(button)[4]).toHaveTextContent(/svc-mapping.*Reading sources/);
  });

  it("follows the order the Environments list showed, names it did not show last", async () => {
    rememberListOrder(["np-invalid", "kinds", "expectations"]);
    api.useList("environments-mixed");
    const { button } = await open();
    await until(() => expect(items(button)).toHaveLength(5));
    expect(hrefs(button)).toEqual(
      ["np-invalid", "kinds", "expectations", "cluster-namespaces", "svc-mapping"].map((n) => "/e/" + n),
    );
  });

  it("marks the filter field with a search icon", async () => {
    await openListed();
    expect(filter().parentElement?.querySelector("svg")).not.toBeNull();
  });

  it("filters case-insensitively and says when nothing matches", async () => {
    const { u, button } = await openListed();
    await u.type(filter(), "EXP");
    expect(hrefs(button)).toEqual(["/e/expectations"]);
    await u.clear(filter());
    await u.type(filter(), "zzz");
    expect(items(button)).toHaveLength(0);
    testOverviewHas("No environment matches “zzz”.", menuText(button));
    expect(within(menu(button)).getByRole("link", { name: "All environments" })).toBeInTheDocument();
  });

  it("ArrowDown and ArrowUp move between the filter and the items without wrapping", async () => {
    const { u, button } = await openListed();
    await u.keyboard("{ArrowDown}");
    expect(items(button)[0]).toHaveFocus();
    await u.keyboard("{ArrowDown}");
    expect(items(button)[1]).toHaveFocus();
    await u.keyboard("{ArrowUp}");
    expect(items(button)[0]).toHaveFocus();
    await u.keyboard("{ArrowUp}");
    expect(filter()).toHaveFocus();
    await u.keyboard("{ArrowUp}");
    expect(filter()).toHaveFocus();
    for (let i = 0; i < 8; i++) await u.keyboard("{ArrowDown}");
    const links = allLinks(button);
    expect(links[links.length - 1]).toHaveFocus();
  });

  it("Escape closes and focuses the button", async () => {
    const { u, button } = await openListed();
    await u.keyboard("{ArrowDown}");
    await u.keyboard("{Escape}");
    expectClosed(button);
    expect(button).toHaveFocus();
  });

  it.each([
    ["Enter", "{Enter}"],
    ["Space", " "],
    ["ArrowDown", "{ArrowDown}"],
  ])("%s on the button opens it with a cleared, focused filter", async (_n, key) => {
    const { u, button } = await openListed();
    await u.type(filter(), "zzz");
    await u.keyboard("{Escape}");
    await u.keyboard(key);
    expect(button).toHaveAttribute("aria-expanded", "true");
    expect(filter()).toHaveFocus();
    expect(filter()).toHaveValue("");
  });

  it("choosing an item navigates, closes and focuses the button", async () => {
    const { u, button } = await openListed();
    await u.click(items(button)[1]!);
    expect(where()).toBe("/e/expectations");
    const next = await until(() => testOverviewButton("Environment expectations"));
    expectClosed(next);
    await until(() => expect(next).toHaveFocus());
  });

  it("coming Back to an entry reached through the selector does not focus the button", async () => {
    const { u, button } = await openListed();
    await u.click(items(button)[1]!);
    const chosen = await until(() => testOverviewButton("Environment expectations"));
    await until(() => expect(chosen).toHaveFocus());
    await u.click(screen.getByRole("link", { name: "Suiro, all environments" }));
    await until(() => testOverviewH1("Environments"));
    await act(async () => nav.go(-1));
    expect(where()).toBe("/e/expectations");
    const back = await until(() => testOverviewButton("Environment expectations"));
    await until(() => testOverviewH2("Result"));
    await act(async () => {
      await new Promise((r) => setTimeout(r, 200));
    });
    expect(back).not.toHaveFocus();
  });

  it("choosing the environment already shown closes the menu, and coming Back later does not focus the button", async () => {
    const { u, button } = await openListed();
    await u.click(items(button)[2]!);
    expect(where()).toBe("/e/kinds");
    const chosen = await until(() => testOverviewButton("Environment kinds"));
    expectClosed(chosen);
    await until(() => expect(chosen).toHaveFocus());
    await u.click(screen.getByRole("link", { name: "Suiro, all environments" }));
    await until(() => testOverviewH1("Environments"));
    await act(async () => nav.go(-1));
    expect(where()).toBe("/e/kinds");
    const back = await until(() => testOverviewButton("Environment kinds"));
    await until(() => testOverviewH2("Result"));
    await act(async () => {
      await new Promise((r) => setTimeout(r, 200));
    });
    expect(back).not.toHaveFocus();
  });

  it("stays open with its filter and focus when the list answers after a resumed arrival", async () => {
    localStorage.setItem(LAST_ENVIRONMENT_KEY, "kinds");
    const h = hold();
    api.list = h.reply;
    const u = userEvent.setup();
    renderPage({ path: "/" });
    await u.click(await until(() => testOverviewButton("Environment kinds")));
    await u.type(filter(), "exp");
    h.release({ body: fixture("environments") });
    await until(() => expect(api.sourcesCalls()).toBeGreaterThan(0));
    await act(async () => {
      await new Promise((r) => setTimeout(r, 200));
    });
    expect(where()).toBe("/e/kinds");
    const button = testOverviewButton("Environment kinds");
    expect(button).toHaveAttribute("aria-expanded", "true");
    expect(filter()).toHaveValue("exp");
    expect(menu(button).contains(document.activeElement)).toBe(true);
    expect(hrefs(button)).toEqual(["/e/expectations"]);
  });

  it("All environments goes to the Environments page", async () => {
    const { u, button } = await openListed();
    await u.click(within(menu(button)).getByRole("link", { name: "All environments" }));
    await until(() => testOverviewH1("Environments"));
    expect(where()).toBe("/environments");
  });

  it("a click outside closes it", async () => {
    const { u, button } = await openListed();
    await u.click(testOverviewH1("Overview"));
    expectClosed(button);
  });

  it("a route change within the same environment closes it", async () => {
    const u = userEvent.setup();
    renderPage({ entries: ["/e/kinds?x=1", "/e/kinds"] });
    const button = await until(() => testOverviewButton("Environment kinds"));
    await u.click(button);
    await until(() => expect(items(button)).toHaveLength(3));
    expect(button).toHaveAttribute("aria-expanded", "true");
    await act(async () => nav.go(-1));
    await until(() => expect(where()).toBe("/e/kinds?x=1"));
    const after = testOverviewButton("Environment kinds");
    expect(after).toHaveAttribute("aria-expanded", "false");
    expect(queryFilter()).toBeNull();
  });

  it("tabbing past the last link closes it", async () => {
    const { u, button } = await openListed();
    for (let i = 0; i < 6 && button.getAttribute("aria-expanded") === "true"; i++) await u.tab();
    expectClosed(button);
  });

  it("says Loading environments while the list is pending, then lists them", async () => {
    const h = hold();
    api.list = h.reply;
    const { button } = await open();
    testOverviewHas("Loading environments…", menuText(button));
    h.release({ body: fixture("environments") });
    await until(() => expect(items(button)).toHaveLength(3));
  });

  it.each([
    ["unreachable", "network" as const, "Can't reach the Suiro server."],
    ["a 500", problem500, "The Suiro server returned an error (HTTP 500)."],
  ])("shows the error text when the list is %s and there is no data", async (_t, reply, message) => {
    api.list = reply;
    const { button } = await open();
    await until(() => testOverviewHas(message, menuText(button)));
    expect(items(button)).toHaveLength(0);
  });

  it("lists a single environment", async () => {
    api.useList("environments-partial");
    const { button } = await open();
    await until(() => expect(hrefs(button)).toEqual(["/e/kinds"]));
  });

  it("carries a long name in title on the button and the item", async () => {
    api.useList("environments-long-name");
    const { button } = await open("/e/" + LONG, "Environment " + LONG);
    await until(() => expect(items(button)).toHaveLength(3));
    const titled = (el: HTMLElement) =>
      [el, ...Array.from(el.querySelectorAll("[title]"))].some((n) => n.getAttribute("title") === LONG);
    expect(titled(button)).toBe(true);
    expect(titled(items(button)[0]!)).toBe(true);
  });

  it("on the not-found screen lists the items with no current one", async () => {
    const { button } = await open("/e/qa-old", "Select environment");
    await until(() => expect(items(button)).toHaveLength(3));
    for (const a of items(button)) expect(a).not.toHaveAttribute("aria-current");
  });
});
