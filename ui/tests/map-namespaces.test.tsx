import "@testing-library/jest-dom/vitest";
import { act, fireEvent, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { until, where } from "./environments-helpers";
import { testOverviewButton, testOverviewHas, testOverviewLacks } from "./overview-helpers";
import {
  testMapAddress,
  testMapArrow,
  testMapArrowNames,
  testMapArrows,
  testMapDrawn,
  testMapMark,
  testMapNarrow,
  testMapNodeLink,
  testMapNodeLinks,
  testMapPage,
  testMapParams,
  testMapQuerySection,
  testMapSection,
  testMapSummaryDouble,
  testMapUser,
} from "./map-dom-helpers";
import {
  fakePathsFiltering,
  testPathsButton,
  testPathsDb,
  testPathsLoaded,
  testPathsOpen,
  testPathsQuery,
  testPathsSetup,
  testPathsUrl,
} from "./paths-helpers";

const api = testPathsSetup();
afterEach(() => vi.unstubAllGlobals());

const PORTS_LINE =
  "The port filter is not applied here: arrows between namespaces carry no ports. Open a namespace to use it.";
const RULES = "Arrows are rules, not observed traffic.";
const NOT_CONNECTED = "Not connected in this view:";
const HIDDEN_27 = "27 more connections are written on the boxes. Point at a box, or tab to it, to see its arrows.";
const ALL_VERDICTS = ["allow", "deny", "placement", "unknown"];
const AT_REST = ["analytics to data: open, 2 allow", "sandbox to data: unknown, 2 unknown"];
const has = (s: string) => expect(testOverviewLacks(s)).toBe(false);
const lacks = (s: string) => expect(testOverviewLacks(s)).toBe(true);
const noCanvas = () => expect(document.querySelector(".react-flow")).toBeNull();

async function open(more = "", label?: string | RegExp) {
  api.server.use(fakePathsFiltering());
  testPathsOpen(testMapAddress(more));
  await testMapDrawn(label);
  return testMapUser();
}
const boxTexts = () => testMapNodeLinks(testMapSection()).map((a) => a.textContent ?? "");

describe("the namespace map of analysis 1", () => {
  it("draws two arrows and says the rest on the boxes", async () => {
    await open("", "7 boxes, 2 arrows drawn; the list view has the same paths.");
    expect(testMapSection()).toHaveAttribute("tabindex", "-1");
    expect(testMapNodeLinks(testMapSection())).toHaveLength(7);
    expect(testMapArrowNames()).toEqual(AT_REST);
    expect(boxTexts().filter((t) => t.includes("Open to every source"))).toHaveLength(6);
    expect(testMapNodeLink("namespace", "data")).toHaveTextContent(/^data.*1 workload/);
    expect(testMapNodeLink("namespace", "data")).not.toHaveTextContent("every");
    expect(testMapNodeLink("endpoint", "internet")).toHaveTextContent(/internet.*external.*Open to every source/);
    has("3 blocked pairs are not drawn.");
    has(HIDDEN_27);
    has(RULES);
    lacks(NOT_CONNECTED);
    lacks(PORTS_LINE);
    expect(screen.queryByRole("link", { name: "← All namespaces" })).toBeNull();
  });

  it("gives each arrow the same text as its accessible name and its title", async () => {
    await open();
    for (const a of testMapArrows()) {
      expect(a.querySelector("title")?.textContent).toBe(a.getAttribute("aria-label"));
    }
  });

  it("asks for no path list", async () => {
    await open();
    expect(api.lists()).toEqual([]);
  });

  it("explains the four arrow styles under the canvas", async () => {
    await open();
    for (const [name, title] of [
      ["Open", "Every path of the pair is allowed."],
      ["Partly open", "Some paths are allowed, or only from some addresses."],
      ["Unknown", "No path is known to be allowed, and at least one could not be decided."],
      ["Blocked", "Every path is denied."],
    ] as const) {
      expect(screen.getByTitle(title).textContent?.trim()).toBe(name);
    }
  });

  it("reads the default verdicts on the Verdict button", async () => {
    await open();
    expect(testPathsButton("Verdict: Allow, Placement, Unknown")).toBeInTheDocument();
  });

  it("'Show them' writes all four verdicts", async () => {
    const u = await open();
    await u.click(screen.getByRole("link", { name: "Show them" }));
    expect(testMapParams("verdict").sort()).toEqual(ALL_VERDICTS);
    expect(testMapParams("view")).toEqual(["map"]);
    await until(() => lacks("are not drawn."));
  });

  it("draws only the chosen verdicts and counts the pairs left out", async () => {
    const u = await open("&verdict=deny", "4 boxes, 3 arrows drawn; the list view has the same paths.");
    has("29 pairs without the chosen verdicts are not drawn.");
    await u.click(screen.getByRole("link", { name: "Show every pair" }));
    expect(testMapParams("verdict").sort()).toEqual(ALL_VERDICTS);
  });

  it("lists the boxes without a chosen arrow as not connected", async () => {
    await open("&verdict=unknown", /^2 boxes, 1 arrow/);
    has("31 pairs without the chosen verdicts are not drawn.");
    const line = await until(() => {
      const hit = [...document.querySelectorAll("p, div, li, span")]
        .filter((e) => e.textContent?.startsWith(NOT_CONNECTED))
        .at(-1);
      if (!hit) throw new Error("no line");
      return hit.textContent!;
    });
    const names = line.slice(NOT_CONNECTED.length).split(",").map((s) => s.trim());
    expect(names.sort()).toEqual(["analytics", "external-private", "internet", "link-local", "marketing"]);
  });

  it("says that the port filter is not applied, and applies it once a namespace is open", async () => {
    const u = await open("&ports=tcp%2F5432");
    has(PORTS_LINE);
    await u.click(testMapNodeLink("namespace", "data"));
    await until(() => expect(api.lists()).toHaveLength(1));
    expect(testPathsUrl(api.lists()[0]!).searchParams.get("ports")).toBe("tcp/5432");
    lacks(PORTS_LINE);
  });
});

describe("other recorded analyses", () => {
  it("analysis 3: six arrows; calico is unknown both ways", async () => {
    testPathsOpen("/e/kinds/paths?view=map");
    await testMapDrawn("7 boxes, 6 arrows drawn; the list view has the same paths.");
    expect(testMapNodeLink("namespace", "calico")).toHaveTextContent("Unknown from every source");
    expect(testMapNodeLink("namespace", "calico")).toHaveTextContent("Unknown to every destination");
    lacks("are not drawn.");
  });

  it("analysis 2: payments is partly open to every source; three arrows", async () => {
    testPathsOpen("/e/expectations/paths?view=map");
    await testMapDrawn("4 boxes, 3 arrows drawn; the list view has the same paths.");
    expect(testMapNodeLink("namespace", "payments")).toHaveTextContent("Partly open to every source");
  });

  it("shows a hidden endpoint as a box with its raw key", async () => {
    api.server.use(
      testMapSummaryDouble((s) => {
        s.endpoints = s.endpoints.filter((e: { key: string }) => e.key !== "external-private");
      }),
    );
    await open();
    expect(testMapNodeLink("endpoint", "external-private")).toHaveTextContent(/external-private.*hidden endpoint/);
  });
});

describe("nothing to draw, or too much", () => {
  const allDeny = testMapSummaryDouble((s) => {
    for (const e of s.edges) e.verdicts = { allow: 0, deny: 2, placement: 0, unknown: 0 };
  });

  it("says every path is blocked and shows the blocked pairs on request", async () => {
    api.server.use(allDeny);
    testPathsOpen(testMapAddress());
    await until(() => testOverviewHas("Every path in this view is blocked."));
    noCanvas();
    const u = testMapUser();
    await u.click(
      screen.queryByRole("button", { name: "Show blocked pairs" }) ??
        screen.getByRole("link", { name: "Show blocked pairs" }),
    );
    expect(testMapParams("verdict").sort()).toEqual(ALL_VERDICTS);
    await testMapDrawn();
  });

  it("says no path has the chosen verdicts", async () => {
    testPathsOpen(testMapAddress("&verdict=placement"));
    await until(() => testOverviewHas("No path in this view has the chosen verdicts."));
    noCanvas();
    expect(
      screen.queryByRole("button", { name: "Show every pair" }) ?? screen.queryAllByRole("link", { name: "Show every pair" })[0],
    ).toBeTruthy();
  });

  /** `n` namespaces that all reach the internet: n + 1 boxes. */
  const many = (n: number) =>
    testMapSummaryDouble((s) => {
      s.edges = Array.from({ length: n }, (_, i) => ({
        source: { namespace: `ns-${String(i).padStart(3, "0")}` },
        destination: { endpoint: "internet" },
        verdicts: { allow: 1, deny: 0, placement: 0, unknown: 0 },
      }));
    });

  it("draws 150 boxes", async () => {
    api.server.use(many(149));
    testPathsOpen(testMapAddress());
    await testMapDrawn(/^150 boxes, /);
  });

  it("does not draw 151, and offers the list", async () => {
    api.server.use(many(150));
    testPathsOpen(testMapAddress());
    await until(() =>
      testOverviewHas(
        "This view has 151 namespaces and networks, too many to draw. Narrow it with the filters above, or use the list.",
      ),
    );
    noCanvas();
    await testMapUser().click(screen.getByRole("link", { name: "Show as list" }));
    expect(testMapParams("view")).toEqual([]);
  });
});

describe("the view switch", () => {
  const view = () => screen.getByRole("navigation", { name: "View" });

  it("is a nav with List and Map above Filters; Map keeps the filters", async () => {
    api.server.use(fakePathsFiltering());
    testPathsOpen(testMapPage);
    await testPathsLoaded(64);
    expect(within(view()).getAllByRole("link").map((a) => a.textContent)).toEqual(["List", "Map"]);
    const filter = testPathsButton("Verdict: Any");
    expect(view().compareDocumentPosition(filter) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    await testMapUser().click(within(view()).getByRole("link", { name: "Map" }));
    expect(where()).toBe(testMapAddress());
    await testMapDrawn();
    expect(screen.queryByRole("table", { name: "Paths" })).toBeNull();
  });

  it("List from the map keeps the filters and drops pair.*", async () => {
    const q = new URLSearchParams({ "pair.source": "internet", "pair.destination": testPathsDb });
    const u = await open(`&namespace=data&verdict=allow&verdict=unknown&${q.toString()}`);
    await u.click(within(view()).getByRole("link", { name: "List" }));
    expect(testPathsQuery(where())).toBe("namespace=data&verdict=allow&verdict=unknown");
    await until(() => expect(screen.getByRole("table", { name: "Paths" })).toBeInTheDocument());
  });

  it("sends no limit=200 request on the map", async () => {
    await open("&namespace=data");
    await until(() => expect(api.lists().length).toBeGreaterThan(0));
    for (const l of api.lists()) expect(testPathsUrl(l).searchParams.get("limit")).toBe("1000");
  });

  it("is kept by the environment switch", async () => {
    api.use("mixed");
    testPathsOpen(testMapAddress("&verdict=deny"));
    const button = await until(() => testOverviewButton("Environment cluster-namespaces"));
    await testMapUser().click(button);
    const menu = () => document.getElementById(button.getAttribute("aria-controls") ?? "")!;
    const kinds = await until(() => within(menu()).getByRole("link", { name: /^kinds/ }));
    const href = testPathsUrl(kinds.getAttribute("href")!);
    expect(href.pathname).toBe("/e/kinds/paths");
    expect(testPathsQuery(kinds.getAttribute("href")!)).toBe("verdict=deny&view=map");
  });
});

describe("a narrow window", () => {
  it("shows the list under a note, without the switch", async () => {
    testMapNarrow(true);
    testPathsOpen(testMapAddress());
    await testPathsLoaded(64);
    has("The map needs a wider window.");
    expect(screen.queryByRole("navigation", { name: "View" })).toBeNull();
    expect(testMapQuerySection()).toBeNull();
    noCanvas();
    expect(testPathsUrl(api.lists()[0]!).searchParams.get("limit")).toBe("200");
  });

  it("hides the switch on the list view too, without the note", async () => {
    testMapNarrow(true);
    testPathsOpen(testMapPage);
    await testPathsLoaded(64);
    lacks("The map needs a wider window.");
    expect(screen.queryByRole("navigation", { name: "View" })).toBeNull();
  });

  it("draws the map in a wide window", async () => {
    testMapNarrow(false);
    await open();
    lacks("The map needs a wider window.");
  });
});

describe("pointing at a box", () => {
  const unrelated = () => testMapArrow("analytics to data: open, 2 allow");
  const marketing = () => testMapNodeLink("namespace", "marketing");
  const touching = () => testMapArrows().filter((a) => /(^marketing | to marketing:)/.test(a.getAttribute("aria-label")!));
  const restored = (rest: string) =>
    until(() => {
      expect(testMapArrowNames()).toEqual(AT_REST);
      expect(testMapMark(unrelated())).toBe(rest);
    });
  /** Its ten arrows are drawn, unmarked; the arrows of others stay, faded. */
  const active = (rest: string) =>
    until(() => {
      expect(touching()).toHaveLength(10);
      expect(testMapMark(unrelated())).not.toBe(rest);
    });

  it("shows its arrows and fades the others, keeps them on an arrow, restores on leaving", async () => {
    const u = await open();
    const rest = testMapMark(unrelated());
    await u.hover(marketing());
    await active(rest);
    await u.hover(testMapArrow("marketing to internet: open, 2 allow"));
    await active(rest);
    await u.hover(document.body);
    await restored(rest);
  });

  it("clears on a click on the pane", async () => {
    const u = await open();
    const rest = testMapMark(unrelated());
    await u.hover(marketing());
    await active(rest);
    fireEvent.click(document.querySelector(".react-flow__pane")!);
    await restored(rest);
  });

  it("does the same on focus, and clears when focus leaves the canvas", async () => {
    await open();
    const rest = testMapMark(unrelated());
    act(() => marketing().focus());
    await active(rest);
    act(() => testPathsButton("Verdict: Allow, Placement, Unknown").focus());
    await restored(rest);
  });

  it("clears when focus moves to a link above the canvas, inside the same section", async () => {
    await open();
    const rest = testMapMark(unrelated());
    act(() => marketing().focus());
    await active(rest);
    act(() => screen.getByRole("link", { name: "Show them" }).focus());
    await restored(rest);
  });

  it("keeps the arrows while focus moves from a box to one of its arrows", async () => {
    await open();
    const rest = testMapMark(unrelated());
    act(() => marketing().focus());
    await active(rest);
    act(() => testMapArrow("marketing to internet: open, 2 allow").focus());
    await active(rest);
  });

  it("keeps an arrow shown only for the active box when the section takes the focus, until its click opens it", async () => {
    const u = await open();
    const rest = testMapMark(unrelated());
    const label = "marketing to internet: open, 2 allow";
    expect(testMapArrowNames()).not.toContain(label);
    act(() => marketing().focus());
    await active(rest);
    act(() => testMapArrow(label).focus());
    await active(rest);
    act(() => testMapSection().focus());
    expect(testMapArrowNames()).toContain(label);
    await u.click(testMapArrow(label));
    await until(() => {
      expect(testMapParams("sourceNamespace")).toEqual(["marketing"]);
      expect(testMapParams("destination")).toEqual(["internet"]);
    });
  });
});

describe("opening from the map", () => {
  it("opens a namespace with one request of 1000 and no verdict, and comes back", async () => {
    const u = await open("&verdict=allow&verdict=deny&ports=tcp%2F5432");
    await u.click(testMapNodeLink("namespace", "data"));
    expect(testMapParams("namespace")).toEqual(["data"]);
    expect(testMapParams("view")).toEqual(["map"]);
    await until(() => expect(api.lists()).toHaveLength(1));
    const q = testPathsUrl(api.lists()[0]!).searchParams;
    expect(q.get("limit")).toBe("1000");
    expect(q.getAll("namespace")).toEqual(["data"]);
    expect(q.has("verdict")).toBe(false);
    const back = await until(() => screen.getByRole("link", { name: "← All namespaces" }));
    await u.click(back);
    expect(testPathsQuery(where())).toBe("ports=tcp/5432&verdict=allow&verdict=deny&view=map");
  });

  it("opens a network box as that endpoint", async () => {
    const u = await open();
    await u.click(testMapNodeLink("endpoint", "internet"));
    expect(testPathsQuery(where())).toBe("endpoint=internet&view=map");
  });

  it("puts the direction of a namespace arrow in the address", async () => {
    const u = await open();
    await u.click(testMapArrow("analytics to data: open, 2 allow"));
    expect(testPathsQuery(where())).toBe("destinationNamespace=data&sourceNamespace=analytics&view=map");
  });

  it.each([
    ["internet to analytics: open, 2 allow", "destinationNamespace=analytics&source=internet&view=map"],
    ["analytics to internet: open, 2 allow", "destination=internet&sourceNamespace=analytics&view=map"],
  ])("uses source or destination for a network end: %s", async (name, query) => {
    const u = await open();
    await u.hover(testMapNodeLink("endpoint", "internet"));
    await u.click(await until(() => testMapArrow(name)));
    expect(testPathsQuery(where())).toBe(query);
  });
});

describe("keyboard", () => {
  it("tabs through all boxes, then arrows", async () => {
    const u = await open();
    const boxes = testMapNodeLinks(testMapSection());
    act(() => testMapSection().focus());
    const order: string[] = [];
    const seen = new Set<Element>();
    for (let i = 0; i < 60; i++) {
      await u.tab();
      const at = document.activeElement!;
      if (!testMapSection().contains(at) || seen.has(at)) break;
      seen.add(at);
      if (boxes.includes(at as HTMLElement)) order.push("box");
      else if (at.getAttribute("aria-label")?.includes(" to ")) order.push(at.getAttribute("aria-label")!);
    }
    expect(order.slice(0, 7)).toEqual(Array<string>(7).fill("box"));
    expect(order.slice(7)).not.toContain("box");
    expect(order).toEqual(expect.arrayContaining(AT_REST));
  });

  it("opens by Enter and keeps the focus in the map after the redraw", async () => {
    const u = await open();
    act(() => testMapNodeLink("namespace", "data").focus());
    await u.keyboard("{Enter}");
    expect(testMapParams("namespace")).toEqual(["data"]);
    await until(() => expect(screen.getByRole("link", { name: "← All namespaces" })).toBeInTheDocument());
    await testMapDrawn();
    expect(testMapSection().contains(document.activeElement)).toBe(true);
  });
});
