import "@testing-library/jest-dom/vitest";
import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { openPairChanges, openPathChanges, pairText, readPair } from "../src/lib/open-path";
import { keepPathFilters } from "../src/lib/path-filter";
import { fixture, until } from "./environments-helpers";
import { testOverviewLacks } from "./overview-helpers";
import {
  testMapAddress,
  testMapArrows,
  testMapDrawn,
  testMapParams,
  testMapSection,
  testMapUser,
} from "./map-dom-helpers";
import {
  fakePathsFiltering,
  fakePathsOn,
  fakePathsReply,
  testPathsAt,
  testPathsButton,
  testPathsDb,
  testPathsMailer,
  testPathsOpen,
  testPathsQuery,
  testPathsReader,
  testPathsSetup,
  testPathsUrl,
} from "./paths-helpers";

const api = testPathsSetup();
const NO_ROWS = "No paths between these two in this view.";
const PAIR = `${testPathsReader} → ${testPathsDb}`;

describe("pair addresses", () => {
  const params = (source: string, destination: string) =>
    new URLSearchParams({ "pair.source": source, "pair.destination": destination });

  it("reads a whole pair and writes it as one line", () => {
    expect(readPair(params(testPathsReader, testPathsDb))).toEqual({ source: testPathsReader, destination: testPathsDb });
    expect(pairText({ source: testPathsReader, destination: testPathsDb })).toBe(PAIR);
  });

  it.each(["pair.source=internet", "pair.destination=internet", "pair.source=&pair.destination=internet", ""])(
    "reads nothing from %j",
    (q) => {
      expect(readPair(new URLSearchParams(q))).toBeFalsy();
    },
  );

  it("holds either a pair or a path", () => {
    expect(openPairChanges({ source: "a", destination: "b" })).toMatchObject({
      "pair.source": "a",
      "pair.destination": "b",
    });
    expect(openPathChanges({ source: "a", destination: "b", ports: "tcp/1" })).toMatchObject({
      "pair.source": null,
      "pair.destination": null,
    });
  });

  it("keeps the view with the filters", () => {
    expect(testPathsQuery(keepPathFilters("?view=map&namespace=data&x=1") || "?")).toBe("namespace=data&view=map");
  });
});

const arrow = (pair: string): HTMLElement => {
  const a = testMapSection().querySelector<HTMLElement>(`a[data-path="${pair}"]`);
  if (!a) throw new Error("no arrow " + pair);
  return a;
};
const heading = () => screen.getByRole("heading", { level: 2, name: "reader → db" });
const panel = () => heading().closest<HTMLElement>("aside, [role='complementary']")!;
const ranges = () =>
  within(panel())
    .getAllByRole("link")
    .filter((a) => testPathsUrl(a.getAttribute("href")!).searchParams.has("path.ports"));
const portsOf = (a: HTMLElement) => testPathsUrl(a.getAttribute("href")!).searchParams.get("path.ports")!;

async function open(more = "&namespace=data") {
  api.server.use(fakePathsFiltering());
  testPathsOpen(testMapAddress(more));
  await testMapDrawn();
  return testMapUser();
}

async function openPair() {
  const u = await open();
  await u.click(arrow(PAIR));
  await until(heading);
  return u;
}

describe("the pair panel", () => {
  it("names each workload arrow by its pair", async () => {
    await open();
    expect(testMapArrows().length).toBeGreaterThan(0);
    for (const a of testMapArrows()) expect(a.getAttribute("data-path")).toContain(" → ");
  });

  it("opens from an arrow with one link per port range", async () => {
    await openPair();
    expect(testMapParams("pair.source")).toEqual([testPathsReader]);
    expect(testMapParams("pair.destination")).toEqual([testPathsDb]);
    expect(testMapParams("path.source")).toEqual([]);
    expect(testMapParams("view")).toEqual(["map"]);
    await until(() => expect(ranges()).toHaveLength(2));
    expect(ranges().map(portsOf).sort()).toEqual(["tcp/0-65535", "udp/0-65535"]);
    for (const r of ranges()) {
      expect(r.textContent).toMatch(/tcp|udp/i);
      expect(r.textContent).toMatch(/allow/i);
    }
    expect(api.lists()).toHaveLength(1);
  });

  it("goes on to the gate chain and back to all ports", async () => {
    const u = await openPair();
    await u.click((await until(ranges)).find((a) => portsOf(a) === "tcp/0-65535")!);
    expect(testMapParams("path.ports")).toEqual(["tcp/0-65535"]);
    expect(testMapParams("pair.source")).toEqual([]);
    expect(testMapParams("view")).toEqual(["map"]);
    await until(() => expect(api.details()).toHaveLength(1));
    expect(testPathsButton("Back to map")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Back to list" })).toBeNull();
    await u.click(await until(() => screen.getByRole("link", { name: "← All ports" })));
    expect(testMapParams("pair.source")).toEqual([testPathsReader]);
    expect(testMapParams("path.source")).toEqual([]);
    await until(() => expect(ranges()).toHaveLength(2));
  });

  it("lists the paths of the pair", async () => {
    const u = await openPair();
    await u.click(await until(() => screen.getByRole("link", { name: "List these paths" })));
    expect(testMapParams("view")).toEqual([]);
    expect(testMapParams("pair.source")).toEqual([]);
    expect(testMapParams("source")).toEqual([testPathsReader]);
    expect(testMapParams("destination")).toEqual([testPathsDb]);
  });

  it.each(["Close panel", "Back to map"])("from a path, %s returns the focus to the arrow", async (how) => {
    const u = await openPair();
    await u.click((await until(ranges))[0]!);
    await until(() => expect(api.details()).toHaveLength(1));
    await u.click(testPathsButton(how));
    await until(() => expect(document.activeElement).toBe(arrow(PAIR)));
    expect(testMapParams("path.source")).toEqual([]);
    expect(testMapParams("pair.source")).toEqual([]);
  });

  it("closes by Escape and returns the focus to the arrow", async () => {
    const u = await openPair();
    await until(() => expect(panel().contains(document.activeElement)).toBe(true));
    await u.keyboard("{Escape}");
    expect(screen.queryByRole("heading", { level: 2, name: "reader → db" })).toBeNull();
    await until(() => expect(document.activeElement).toBe(arrow(PAIR)));
  });

  it("says when the view has no path between the two", async () => {
    const q = new URLSearchParams({ "pair.source": testPathsMailer, "pair.destination": "nowhere" });
    await open(`&namespace=data&${q.toString()}`);
    await until(() => expect(testOverviewLacks(NO_ROWS)).toBe(false));
  });

  it("always draws the arrow of the open pair, even one written on the boxes", async () => {
    const pair = `k8s:apps/Deployment/default/proxy → k8s:apps/StatefulSet/default/db`;
    api.use("paths-many");
    const items = [...fixture("paths-24-page-1").items, ...fixture("paths-24-page-2").items];
    api.server.use(fakePathsOn("/api/v1/analyses/24/paths", () => fakePathsReply({ items })));
    const q = new URLSearchParams({
      "pair.source": "k8s:apps/Deployment/default/proxy",
      "pair.destination": "k8s:apps/StatefulSet/default/db",
    });
    testPathsOpen(`/e/workloads/paths?view=map&namespace=default&${q.toString()}`);
    await testMapDrawn();
    await until(() => expect(testMapArrows().map((a) => a.getAttribute("data-path"))).toEqual([pair]));
  });

  it("ignores a half-written pair without a word", async () => {
    await open(`&namespace=data&pair.source=${encodeURIComponent(testPathsReader)}`);
    expect(screen.queryByRole("heading", { level: 2 })).toBeNull();
    expect(testOverviewLacks("Ignored")).toBe(true);
    expect(testOverviewLacks(NO_ROWS)).toBe(true);
  });

  it("is not shown on the namespace map", async () => {
    const q = new URLSearchParams({ "pair.source": testPathsReader, "pair.destination": testPathsDb });
    await open(`&${q.toString()}`);
    expect(screen.queryByRole("heading", { level: 2, name: "reader → db" })).toBeNull();
    expect(api.lists()).toEqual([]);
  });

  it("has no 'All ports' link on the list", async () => {
    testPathsOpen(testPathsAt(testPathsReader, testPathsDb));
    await until(() => expect(api.details()).toHaveLength(1));
    await until(() => expect(testPathsButton("Back to list")).toBeInTheDocument());
    expect(screen.queryByRole("link", { name: "← All ports" })).toBeNull();
  });
});

describe("the open pair under a verdict filter", () => {
  const BLOCKED = `${testPathsMailer} → ${testPathsDb}`;
  const q = new URLSearchParams({ "pair.source": testPathsMailer, "pair.destination": testPathsDb });
  const blockedHeading = () => screen.getByRole("heading", { level: 2, name: "mailer → db" });

  it("keeps the panel and the arrow when Deny is removed, and does not count the pair", async () => {
    const u = await open("&namespace=data&verdict=allow&verdict=placement&verdict=unknown&verdict=deny");
    await u.click(arrow(BLOCKED));
    await until(blockedHeading);
    await u.click(testPathsButton("Verdict: Allow, Deny, Placement, Unknown"));
    await u.click(await until(() => screen.getByRole("checkbox", { name: /^Deny/ })));
    await until(() => expect(testMapParams("verdict")).not.toContain("deny"));
    await until(blockedHeading);
    await until(() => expect(arrow(BLOCKED)).toBeInTheDocument());
    expect(testMapParams("pair.source")).toEqual([testPathsMailer]);
    const hidden = () => {
      const m = /(\d+) pairs? without the chosen verdicts (?:are|is) not drawn\./.exec(testMapSection().textContent ?? "");
      return m ? Number(m[1]) : 0;
    };
    const whileOpen = hidden();
    await u.click(screen.getByRole("button", { name: "Close panel" }));
    await until(() => expect(screen.queryByRole("heading", { level: 2, name: "mailer → db" })).toBeNull());
    await until(() => expect(hidden()).toBe(whileOpen + 1));
  });

  it("draws the arrow when the address opens the pair with the default verdicts", async () => {
    await open(`&namespace=data&${q.toString()}`);
    await until(() => expect(arrow(BLOCKED)).toBeInTheDocument());
    expect(blockedHeading()).toBeInTheDocument();
  });

  it("returns the focus inside the map section on Close when the arrow is not drawn", async () => {
    const u = await open(`&namespace=data&${q.toString()}`);
    await until(blockedHeading);
    await u.click(screen.getByRole("button", { name: "Close panel" }));
    await until(() => expect(screen.queryByRole("heading", { level: 2, name: "mailer → db" })).toBeNull());
    await until(() => expect(testMapSection().contains(document.activeElement)).toBe(true));
  });

  it("draws the open pair when nothing else is, and shows the blocked card after Close", async () => {
    const CARD = "Every path in this view is blocked.";
    const u = await open(`&sourceNamespace=marketing&destinationNamespace=data&${q.toString()}`);
    await until(blockedHeading);
    await until(() => expect(arrow(BLOCKED)).toBeInTheDocument());
    const text = testMapSection().textContent ?? "";
    expect(text).toContain("mailer");
    expect(text).toContain("db");
    expect(testMapArrows()).toHaveLength(1);
    expect(testOverviewLacks(CARD)).toBe(true);
    await u.click(screen.getByRole("button", { name: "Close panel" }));
    await until(() => expect(screen.queryByRole("heading", { level: 2, name: "mailer → db" })).toBeNull());
    await until(() => expect(testOverviewLacks(CARD)).toBe(false));
  });
});
