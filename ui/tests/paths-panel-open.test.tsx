import "@testing-library/jest-dom/vitest";
import { act, fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { fixture, until, where } from "./environments-helpers";
import { testOverviewHas } from "./overview-helpers";
import {
  fakePathsGate,
  fakePathsOn,
  fakePathsReply,
  testPathsAt,
  testPathsButton,
  testPathsCells,
  testPathsDb,
  testPathsLoaded,
  testPathsOpen,
  testPathsPanel,
  testPathsPanelHeading,
  testPathsQueryPanel,
  testPathsReader,
  testPathsRef,
  testPathsRowLink,
  testPathsSetup,
  testPathsUrl,
} from "./paths-helpers";

const api = testPathsSetup();
const PAGE = "/e/cluster-namespaces/paths";
const DENY = testPathsRef("external-private", testPathsDb);
const DETAIL = "/api/v1/analyses/1/paths/detail";
const heading = (name = "external-private → db") => until(() => testPathsPanelHeading(name));
const openRows = () => document.querySelectorAll("a[data-path][aria-current='true']");

async function open() {
  testPathsOpen(PAGE);
  await testPathsLoaded(64);
  return userEvent.setup();
}

describe("opening a path", () => {
  it.each(["click", "Enter"])("opens by %s, marks the row and focuses the heading", async (how) => {
    const u = await open();
    const link = testPathsRowLink(DENY);
    if (how === "click") await u.click(link);
    else {
      act(() => link.focus());
      await u.keyboard("{Enter}");
    }
    const h = await heading();
    await until(() => expect(document.activeElement).toBe(h));
    expect(h).toHaveAttribute("tabindex", "-1");
    expect(testPathsRowLink(DENY)).toHaveAttribute("aria-current", "true");
    expect(openRows()).toHaveLength(1);
    expect(api.details()).toHaveLength(1);
    expect(document.querySelector(".paths-open")).not.toBeNull();
  });

  it.each(["Escape", "Close panel", "Back to list"])("closes by %s and returns focus to the row link", async (how) => {
    const u = await open();
    await u.click(testPathsRowLink(DENY));
    const h = await heading();
    await until(() => expect(document.activeElement).toBe(h));
    if (how === "Escape") await u.keyboard("{Escape}");
    else await u.click(testPathsButton(how));
    expect(testPathsQueryPanel()).toBeNull();
    expect(where()).toBe(PAGE);
    expect(document.querySelector(".paths-open")).toBeNull();
    await until(() => expect(document.activeElement).toBe(testPathsRowLink(DENY)));
  });

  it("focuses the Info link when the open row is not loaded", async () => {
    const u = userEvent.setup();
    api.use("default");
    testPathsOpen(testPathsAt(testPathsReader, "internet", "tcp/1"));
    await testPathsLoaded(64);
    await until(() => testOverviewHas("This path is not in the current analysis."));
    await u.click(testPathsButton("Close panel"));
    await until(() => expect(document.activeElement).toBe(document.querySelector('a[data-path="info"]')));
  });

  it("lets Escape in an open filter menu close only the menu", async () => {
    const u = await open();
    await u.click(testPathsRowLink(DENY));
    await heading();
    await u.click(testPathsButton("Source: Any"));
    expect(screen.queryByLabelText("Filter endpoints")).not.toBeNull();
    await u.keyboard("{Escape}");
    expect(screen.queryByLabelText("Filter endpoints")).toBeNull();
    expect(testPathsPanel()).toBeInTheDocument();
    expect(where()).toContain("path.source=");
  });

  it("has every row link as an ordinary tab stop and no arrow shortcuts", async () => {
    const u = await open();
    const links = Array.from(document.querySelectorAll<HTMLElement>("table a[data-path], [role='table'] a[data-path]"));
    expect(links).toHaveLength(64);
    expect(links.every((l) => l.tabIndex === 0)).toBe(true);
    act(() => links[0]!.focus());
    await u.keyboard("{ArrowDown}");
    expect(document.activeElement).toBe(links[0]);
    await u.tab();
    expect(document.activeElement).toBe(links[1]);
    await u.tab();
    expect(document.activeElement).toBe(links[2]);
    expect(testPathsQueryPanel()).toBeNull();
  });

  it("does not navigate on a modified click", async () => {
    await open();
    fireEvent.click(testPathsRowLink(DENY), { ctrlKey: true });
    fireEvent.click(testPathsRowLink(DENY), { metaKey: true });
    expect(where()).toBe(PAGE);
    expect(testPathsQueryPanel()).toBeNull();
  });

  it("gives an sctp row no link and no chevron", async () => {
    api.use("unknown-values");
    testPathsOpen(PAGE);
    const rows = await testPathsLoaded(64);
    const sctp = rows.filter((r) => r.textContent?.includes("sctp/"));
    expect(sctp.length).toBeGreaterThan(0);
    for (const r of sctp) {
      expect(r.querySelector("a")).toBeNull();
      expect(testPathsCells(r)[0]!.querySelector("a")).toBeNull();
      // The chevron is the aria-hidden cell after the five columns.
      expect(r.querySelector(":scope > [aria-hidden='true']:last-child svg")).toBeNull();
    }
    const plain = rows.find((r) => !r.textContent?.includes("sctp/"))!;
    expect(plain.querySelector("a[data-path]")).not.toBeNull();
    expect(plain.querySelector(":scope > [aria-hidden='true']:last-child svg")).not.toBeNull();
  });

  it("leaves focus alone on a direct link", async () => {
    testPathsOpen(testPathsAt("external-private", testPathsDb));
    await testPathsLoaded(64);
    await heading();
    await until(() => testOverviewHas("db's ingress policies have no rule that allows it."));
    expect(document.activeElement).toBe(document.body);
    expect(testPathsRowLink(DENY)).toHaveAttribute("aria-current", "true");
  });

  it("shows the verdict from the detail for a path no row has, marking none", async () => {
    api.server.use(
      fakePathsOn(DETAIL, () => fakePathsReply(fixture("detail-1-deny"))),
      fakePathsOn("/api/v1/analyses/1/paths", () => fakePathsReply({ items: [] })),
    );
    testPathsOpen(testPathsAt("external-private", testPathsDb, undefined, undefined, "&ports=tcp%2F9999"));
    await until(() => testOverviewHas("external-private cannot reach db on tcp/0-65535"));
    testOverviewHas("Deny", testPathsPanel().textContent!.replace(/\s+/g, ""));
    expect(openRows()).toHaveLength(0);
  });

  it("aborts the first request on a quick change and never shows it", async () => {
    const gate = fakePathsGate();
    let aborted = false;
    api.server.use(
      fakePathsOn(DETAIL, async (u) => {
        if (u.searchParams.get("source") !== "external-private") return fakePathsReply(fixture("detail-1-rules"));
        await gate.wait;
        return fakePathsReply(fixture("detail-1-deny"));
      }),
    );
    api.server.events.on("request:start", ({ request }) => {
      if (testPathsUrl(request.url).searchParams.get("source") === "external-private") {
        request.signal.addEventListener("abort", () => (aborted = true));
      }
    });
    const u = await open();
    await u.click(testPathsRowLink(DENY));
    await until(() => expect(api.details()).toHaveLength(1));
    await u.click(testPathsRowLink(testPathsRef(testPathsReader, testPathsDb)));
    await heading("reader → db");
    await until(() => testOverviewHas("Allowed by"));
    await until(() => expect(aborted).toBe(true));
    gate.open();
    await act(async () => new Promise((r) => setTimeout(r, 100)));
    expect(testPathsPanelHeading("reader → db")).toBeInTheDocument();
    expect(testPathsPanel().textContent).not.toContain("cannot reach");
  });
});
