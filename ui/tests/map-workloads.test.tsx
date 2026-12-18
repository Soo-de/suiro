import "@testing-library/jest-dom/vitest";
import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { advance, fakeClock, fixture, until, where, type Doc } from "./environments-helpers";
import { testOverviewHas, testOverviewLacks } from "./overview-helpers";
import {
  testMapAddress,
  testMapArrows,
  testMapDrawn,
  testMapNodeLink,
  testMapNodeLinks,
  testMapParams,
  testMapSection,
  testMapSummaryDouble,
  testMapUser,
} from "./map-dom-helpers";
import {
  fakePathsFiltering,
  fakePathsGate,
  fakePathsOn,
  fakePathsProblem,
  fakePathsReply,
  testPathsButton,
  testPathsDb,
  testPathsOpen,
  testPathsQuery,
  testPathsReader,
  testPathsSetup,
  testPathsUrl,
} from "./paths-helpers";

const api = testPathsSetup();
const COULD_NOT = "Could not load all paths for the map.";
const NONE = "No paths match these filters.";
const BLOCKED = "Every path in this view is blocked.";
const PATHS24 = "/api/v1/analyses/24/paths";
const MAP24 = "/e/workloads/paths?view=map&namespace=default";

const see = (s: string) => until(() => testOverviewHas(s), 30_000);
const has = (s: string) => expect(testOverviewLacks(s)).toBe(false);
const lacks = (s: string) => expect(testOverviewLacks(s)).toBe(true);
const noCanvas = () => expect(document.querySelector(".react-flow")).toBeNull();
const queries = () => api.lists().map((l) => testPathsUrl(l).searchParams);
const action = (name: string) => screen.queryByRole("button", { name }) ?? screen.getByRole("link", { name });

async function open(more: string) {
  api.server.use(fakePathsFiltering());
  testPathsOpen(testMapAddress(more));
  await testMapDrawn();
  return testMapUser();
}

/** The 280 recorded paths of analysis 24 in two pages, whatever the page size asked for. */
function pages24(second?: () => Response | Promise<Response>) {
  const first = fixture("paths-24-page-1");
  return fakePathsOn(PATHS24, async (u) => {
    if (!u.searchParams.has("cursor")) return fakePathsReply(first);
    return second ? second() : fakePathsReply(fixture("paths-24-page-2"));
  });
}

/** Endless pages of 1000 paths between internet and db; the page numbered `last` has no successor. */
function thousands(last = Infinity) {
  return fakePathsOn(PATHS24, (u) => {
    const page = Number(u.searchParams.get("cursor") ?? "0") + 1;
    const items = Array.from({ length: 1000 }, (_, i) => ({
      key: {
        source: "internet",
        destination: "k8s:apps/StatefulSet/default/db",
        ports: { protocol: "tcp", from: (page - 1) * 1000 + i, to: (page - 1) * 1000 + i },
      },
      verdict: "allow",
    }));
    return fakePathsReply(page < last ? { items, next: String(page) } : { items });
  });
}

/** Analysis 24 with `total` paths in all. */
const summary24 = (total: number) =>
  testMapSummaryDouble((s) => {
    const rest = s.edges
      .flatMap((e: Doc) => Object.values(e.verdicts) as number[])
      .reduce((a: number, b: number) => a + b, 0);
    const inner = s.edges.find((e: Doc) => e.source.namespace && e.destination.namespace);
    inner.verdicts.allow += total - rest;
  }, 24);

function open24(more = "") {
  testPathsOpen(MAP24 + more);
}

describe("loading a workload map", () => {
  it("asks once with limit 1000 and no verdict, and draws the workloads in namespace boxes", async () => {
    await open("&namespace=data&verdict=allow&verdict=unknown");
    expect(api.lists()).toHaveLength(1);
    const q = queries()[0]!;
    expect(q.get("limit")).toBe("1000");
    expect(q.has("verdict")).toBe(false);
    expect(q.getAll("namespace")).toEqual(["data"]);
    expect(testMapNodeLink("endpoint", testPathsDb)).toHaveTextContent(/^db/);
    expect(testMapNodeLink("endpoint", testPathsReader)).toHaveTextContent(/^reader/);
    for (const name of ["analytics", "data", "marketing", "sandbox"]) {
      expect(testMapNodeLink("namespace", name)).toHaveTextContent(name);
    }
    expect(testMapNodeLinks(testMapSection())).toHaveLength(11);
    has("3 pairs without the chosen verdicts are not drawn.");
  });

  it("starts with 'All namespaces' and counts blocked pairs by default", async () => {
    await open("&namespace=data");
    expect(screen.getByRole("link", { name: "← All namespaces" })).toBeInTheDocument();
    has("3 blocked pairs are not drawn.");
    lacks("The port filter is not applied here");
  });

  it("changes the verdicts without a new request", async () => {
    const u = await open("&namespace=data");
    await u.click(testPathsButton("Verdict: Allow, Placement, Unknown"));
    await u.click(screen.getByRole("checkbox", { name: /^Deny/ }));
    expect(testMapParams("verdict")).toContain("deny");
    await testMapDrawn();
    expect(api.lists()).toHaveLength(1);
  });

  it("'Show them' draws the blocked pairs from the loaded paths", async () => {
    const u = await open("&namespace=data");
    await u.click(screen.getByRole("link", { name: "Show them" }));
    await until(() => lacks("are not drawn."));
    await testMapDrawn();
    expect(api.lists()).toHaveLength(1);
  });

  it("opens an endpoint from its node and a namespace from its box header", async () => {
    const u = await open("&namespace=data");
    await u.click(testMapNodeLink("endpoint", testPathsReader));
    expect(testMapParams("endpoint")).toEqual([testPathsReader]);
    expect(testMapParams("view")).toEqual(["map"]);
    await testMapDrawn();
    await u.click(await until(() => testMapNodeLink("namespace", "marketing")));
    expect(testPathsQuery(where())).toBe("namespace=marketing&view=map");
  });

  it("draws an endpoint scope", async () => {
    await open(`&endpoint=${encodeURIComponent(testPathsDb)}`);
    expect(queries()[0]!.get("endpoint")).toBe(testPathsDb);
    expect(testMapNodeLink("endpoint", testPathsReader)).toBeInTheDocument();
  });

  it("follows every page and words the counts as 'shown'", async () => {
    api.use("paths-many");
    api.server.use(pages24());
    open24();
    await testMapDrawn(/ 0 arrows drawn;/);
    expect(queries().map((q) => [q.get("limit"), q.has("cursor"), q.has("verdict")])).toEqual([
      ["1000", false, false],
      ["1000", true, false],
    ]);
    expect(testMapArrows()).toHaveLength(0);
    expect(testMapNodeLink("endpoint", "k8s:apps/StatefulSet/default/db")).toHaveTextContent(
      "Open to 9 of 11 sources shown",
    );
    has("140 more connections are written on the boxes.");
  });

  it("shows the progress and no canvas until the last page is here", async () => {
    const gate = fakePathsGate();
    api.use("paths-many");
    api.server.use(
      pages24(async () => {
        await gate.wait;
        return fakePathsReply(fixture("paths-24-page-2"));
      }),
    );
    open24();
    await see("Loading paths… 200 of 280");
    noCanvas();
    gate.open();
    await testMapDrawn();
    lacks("Loading paths…");
  });

  it("leaves out the total when edges cannot tell it, and says when it takes long", async () => {
    const gate = fakePathsGate();
    fakeClock();
    api.use("paths-many");
    api.server.use(
      pages24(async () => {
        await gate.wait;
        return fakePathsReply(fixture("paths-24-page-2"));
      }),
    );
    open24("&ports=tcp%2F80");
    await see("Loading paths… 200");
    lacks("Loading paths… 200 of");
    await advance(10_000);
    await see("This is taking longer than usual.");
    noCanvas();
    gate.open();
  });
});

describe("a workload map that cannot be complete", () => {
  it("draws nothing when a later page fails, and Retry completes it", async () => {
    let broken = true;
    api.use("paths-many");
    api.server.use(
      pages24(() =>
        broken ? fakePathsProblem(500, "internal-error") : fakePathsReply(fixture("paths-24-page-2")),
      ),
    );
    open24();
    await see(COULD_NOT);
    noCanvas();
    broken = false;
    await testMapUser().click(testPathsButton("Retry"));
    await testMapDrawn();
    lacks(COULD_NOT);
    expect(testMapNodeLink("endpoint", "k8s:apps/StatefulSet/default/db")).toHaveTextContent(
      "Open to 9 of 11 sources shown",
    );
  });

  it("sends no request when edges already count more than 5,000 paths", async () => {
    api.use("paths-many");
    api.server.use(summary24(8400));
    open24();
    await see("This view has 8,400 paths, too many to draw.");
    noCanvas();
    expect(api.lists()).toEqual([]);
  });

  it("asks when edges count exactly 5,000", async () => {
    api.use("paths-many");
    api.server.use(summary24(5000), pages24());
    open24();
    await testMapDrawn();
    expect(api.lists()).toHaveLength(2);
  });

  it("stops at 5,000 loaded with more to come", async () => {
    api.use("paths-many");
    api.server.use(thousands());
    open24("&ports=tcp%2F80");
    await see("This view has more than 5,000 paths, too many to draw.");
    noCanvas();
    expect(api.lists()).toHaveLength(5);
  });

  it("draws exactly 5,000 paths that are all there is", async () => {
    api.use("paths-many");
    api.server.use(thousands(5));
    open24("&ports=tcp%2F80");
    await testMapDrawn();
    lacks("too many to draw");
    expect(api.lists()).toHaveLength(5);
  });

  it("does not draw 151 workloads and networks, and offers the list", async () => {
    api.server.use(
      fakePathsOn("/api/v1/analyses/1/paths", () =>
        fakePathsReply({
          items: Array.from({ length: 150 }, (_, i) => ({
            key: { source: "internet", destination: `ep-${i}`, ports: { protocol: "tcp", from: 1, to: 1 } },
            verdict: "allow",
          })),
        }),
      ),
    );
    testPathsOpen(testMapAddress("&namespace=data"));
    await see(
      "This view has 151 workloads and networks, too many to draw. Narrow it with the filters above, or use the list.",
    );
    noCanvas();
    expect(within(document.body).getByRole("link", { name: "Show as list" })).toBeInTheDocument();
  });
});

describe("a workload map with nothing to draw", () => {
  it("says every path is blocked, and shows them on request", async () => {
    api.server.use(fakePathsFiltering());
    testPathsOpen(testMapAddress("&sourceNamespace=marketing&destinationNamespace=data"));
    await see(BLOCKED);
    noCanvas();
    await testMapUser().click(action("Show blocked pairs"));
    expect(testMapParams("verdict").sort()).toEqual(["allow", "deny", "placement", "unknown"]);
    await testMapDrawn();
    expect(api.lists()).toHaveLength(1);
  });

  it("says no path has the chosen verdicts", async () => {
    api.server.use(fakePathsFiltering());
    testPathsOpen(testMapAddress("&namespace=data&verdict=placement"));
    await see("No path in this view has the chosen verdicts.");
    noCanvas();
    expect(screen.queryAllByRole("button", { name: "Show every pair" }).length +
      screen.queryAllByRole("link", { name: "Show every pair" }).length).toBeGreaterThan(0);
  });

  it("says no paths match when there are none, with Clear filters", async () => {
    api.server.use(fakePathsOn("/api/v1/analyses/1/paths", () => fakePathsReply({ items: [] })));
    testPathsOpen(testMapAddress("&namespace=data"));
    await see(NONE);
    noCanvas();
    expect(screen.getAllByRole("button", { name: "Clear filters" }).length).toBeGreaterThan(0);
  });
});
