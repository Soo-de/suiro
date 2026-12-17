import "@testing-library/jest-dom/vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { VERDICT_DEFINITION } from "../src/lib/verdict";
import { until, where } from "./environments-helpers";
import { testOverviewSquash } from "./overview-helpers";
import {
  testPathsAt,
  testPathsButton,
  testPathsDb,
  testPathsLoaded,
  testPathsOpen,
  testPathsPanel,
  testPathsPanelHeading,
  testPathsQueryButton,
  testPathsQueryPanel,
  testPathsSetup,
} from "./paths-helpers";

const api = testPathsSetup();
const PAGE = "/e/cluster-namespaces/paths";
const infoLink = () => document.querySelector<HTMLElement>('a[data-path="info"]');
const panelText = () => testOverviewSquash(testPathsPanel().textContent ?? "");

const TEXTS = [
  "About paths",
  "Paths shows what the rules allow between two endpoints, per destination port range. Suiro does not send traffic.",
  "Gate",
  "A rule set a connection passes, such as a NetworkPolicy or a Service.",
  "Gate chain",
  "The gates between the two ends, in order. One that blocks is enough to deny the path.",
  "Address range",
  "A part of a network endpoint that the ipBlock rules treat alike; a path can be open from one and closed from another.",
  "Assumptions",
  "Cluster settings the verdict rests on.",
  "Not examined",
  "Parts of the network Suiro did not check; they could still block an allowed path.",
  "Pick a source and destination to check one connection.",
];

function expectInfoTexts() {
  const text = panelText();
  let from = 0;
  for (const t of TEXTS) {
    const at = text.indexOf(testOverviewSquash(t), from);
    expect(at, t).toBeGreaterThanOrEqual(0);
    from = at + 1;
  }
  for (const [v, d] of Object.entries(VERDICT_DEFINITION)) {
    expect(text.toLowerCase()).toContain(v);
    expect(text).toContain(testOverviewSquash(d));
  }
}

describe("Info", () => {
  it("opens from the title link with no path, without tabs, and returns focus on close", async () => {
    const u = userEvent.setup();
    testPathsOpen(PAGE);
    await testPathsLoaded(64);
    expect(infoLink()).toHaveTextContent("Info");
    expect(infoLink()).toHaveAttribute("href", PAGE + "?panel=info");
    await u.click(infoLink()!);
    expect(where()).toBe(PAGE + "?panel=info");
    const h = testPathsPanelHeading("About paths");
    await until(() => expect(document.activeElement).toBe(h));
    expectInfoTexts();
    const panel = within(testPathsPanel());
    expect(panel.queryByRole("link", { name: "Details" })).toBeNull();
    expect(panel.queryByRole("link", { name: "Info" })).toBeNull();
    expect(testPathsButton("Back to list")).toBeInTheDocument();
    await u.click(testPathsButton("Close panel"));
    expect(where()).toBe(PAGE);
    expect(testPathsQueryPanel()).toBeNull();
    await until(() => expect(document.activeElement).toBe(infoLink()));
    expect(api.details()).toEqual([]);
  });

  it("sits beside a path with tabs, the current one marked", async () => {
    const u = userEvent.setup();
    testPathsOpen(testPathsAt("external-private", testPathsDb));
    await testPathsLoaded(64);
    await until(() => testPathsPanelHeading("external-private → db"));
    const tab = (name: string) => within(testPathsPanel()).getByRole("link", { name });
    expect(tab("Details")).toHaveAttribute("aria-current", "true");
    expect(tab("Info")).not.toHaveAttribute("aria-current");
    await u.click(tab("Info"));
    expect(where()).toContain("panel=info");
    expect(tab("Info")).toHaveAttribute("aria-current", "true");
    expect(tab("Details")).not.toHaveAttribute("aria-current");
    testPathsPanelHeading("About paths");
    expectInfoTexts();
    await u.click(tab("Details"));
    expect(where()).not.toContain("panel=");
    await until(() => testPathsPanelHeading("external-private → db"));
  });

  it.each([
    ["Info", "", "About paths"],
    ["Details", "&panel=info", "external-private → db"],
  ])("keeps the focus on the pressed %s tab", async (name, more, title) => {
    const u = userEvent.setup();
    testPathsOpen(testPathsAt("external-private", testPathsDb, undefined, undefined, more));
    await testPathsLoaded(64);
    const tab = () => within(testPathsPanel()).getByRole("link", { name });
    await u.click(await until(tab));
    await until(() => testPathsPanelHeading(title));
    await until(() => expect(tab()).toHaveAttribute("aria-current", "true"));
    expect(document.activeElement).toBe(tab());
  });

  it("moves focus to the heading when the title link opens Info beside a path", async () => {
    const u = userEvent.setup();
    testPathsOpen(testPathsAt("external-private", testPathsDb));
    await testPathsLoaded(64);
    await until(() => testPathsPanelHeading("external-private → db"));
    await u.click(infoLink()!);
    const h = await until(() => testPathsPanelHeading("About paths"));
    await until(() => expect(document.activeElement).toBe(h));
  });

  it("shows on a direct link without moving focus", async () => {
    testPathsOpen(PAGE + "?panel=info");
    await testPathsLoaded(64);
    testPathsPanelHeading("About paths");
    expect(document.activeElement).toBe(document.body);
  });

  it.each([
    ["analyzing", "Paths appear after the first analysis."],
    ["first-failed", "There is no result to show yet."],
  ])("shows in the %s state", async (scenario, line) => {
    api.use(scenario);
    testPathsOpen(PAGE + "?panel=info");
    await until(() => expect(document.body.textContent).toContain(line));
    testPathsPanelHeading("About paths");
  });

  it("keeps the Info link wherever the meta shows", async () => {
    api.use("no-paths");
    testPathsOpen("/e/kinds/paths");
    await until(() => expect(document.body.textContent).toContain("This analysis has no paths."));
    expect(infoLink()).not.toBeNull();
  });

  it("has no path panel without a baseline, and no close button", async () => {
    api.use("analyzing");
    testPathsOpen(testPathsAt("external-private", testPathsDb));
    await until(() => expect(document.body.textContent).toContain("Paths appear after the first analysis."));
    expect(testPathsQueryPanel()).toBeNull();
    expect(testPathsQueryButton("Close panel")).toBeNull();
    expect(screen.queryByRole("link", { name: "Info" })).toBeNull();
    expect(api.details()).toEqual([]);
  });
});
