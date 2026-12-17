import "@testing-library/jest-dom/vitest";
import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { nav, until, where } from "./environments-helpers";
import { testOverviewHas, testOverviewLacks } from "./overview-helpers";
import {
  fakePathsOn,
  fakePathsReply,
  testPathsAction,
  testPathsAll,
  testPathsButton,
  testPathsDb,
  testPathsLine,
  testPathsLoaded,
  testPathsMailer,
  testPathsOpen,
  testPathsQuery,
  testPathsQueryTable,
  testPathsSee,
  testPathsSetup,
  testPathsUrl,
} from "./paths-helpers";

const api = testPathsSetup();
const PAGE = "/e/cluster-namespaces/paths";
const WBE = "k8s:apps/Deployment/shop/wbe";
const HINT = "Pick a source and destination to check one connection.";
const see = (s: string) => until(() => testOverviewHas(s));
const lacks = (s: string) => expect(testOverviewLacks(s)).toBe(true);
const bar = () => screen.queryByRole("img", { name: /^Paths:/ });
const e = encodeURIComponent;

describe("problem lines", () => {
  it("names a missing endpoint, marks its button and shows no count or table", async () => {
    const u = userEvent.setup();
    testPathsOpen(`${PAGE}?source=${e(WBE)}`);
    await see(`${WBE} is not in this analysis.`);
    testOverviewHas("Not listed? See what was read on Overview");
    expect(screen.getByRole("link", { name: "See what was read on Overview" })).toHaveAttribute(
      "href",
      "/e/cluster-namespaces",
    );
    const source = testPathsButton("Source: " + WBE);
    expect(source.className).not.toBe(testPathsButton("Destination: Any").className);
    expect(testPathsQueryTable()).toBeNull();
    expect(testPathsLine("64 paths")).toBeNull();
    expect(bar()).toBeNull();
    await u.click(testPathsAction("Remove filter")!);
    expect(where()).toBe(PAGE);
    await testPathsLoaded(64);
    await act(async () => nav.go(-1));
    expect(where()).toContain("source=");
    await see(`${WBE} is not in this analysis.`);
  });

  it("names a missing namespace without 'Not listed?' and asks for the rest", async () => {
    api.use("mixed");
    testPathsOpen("/e/kinds/paths?namespace=data");
    await testPathsLoaded(90);
    testOverviewHas("data is not in this analysis.");
    lacks("Not listed?");
    expect(testPathsQuery(api.lists()[0]!)).toBe("limit=200&namespace=app&namespace=calico&namespace=cilium&namespace=rollouts");
  });

  it.each(["sourceNamespace", "destinationNamespace"])("removes only the missing value of %s", async (key) => {
    api.server.use(fakePathsOn("/api/v1/analyses/1/paths", () => fakePathsReply({ items: testPathsAll() })));
    const u = userEvent.setup();
    testPathsOpen(`${PAGE}?${key}=data&${key}=shop`);
    await testPathsLoaded(64);
    testOverviewHas("shop is not in this analysis.");
    lacks("data is not in this analysis.");
    expect(testPathsUrl(api.lists()[0]!).searchParams.getAll(key)).toEqual(["data"]);
    await u.click(testPathsAction("Remove filter")!);
    expect(testPathsUrl(where()).searchParams.getAll(key)).toEqual(["data"]);
    lacks("shop is not in this analysis.");
  });
});

describe("empty results", () => {
  it("says no path matches the filters, without a count row", async () => {
    api.use("default");
    const u = userEvent.setup();
    testPathsOpen(PAGE + "?ports=tcp%2F9999&verdict=placement");
    await see("No paths match these filters.");
    expect(testPathsLine("0 paths")).toBeNull();
    expect(bar()).toBeNull();
    const clears = screen.getAllByRole("button", { name: "Clear filters" });
    await u.click(clears[clears.length - 1]!);
    await testPathsLoaded(64);
    expect(where()).toBe(PAGE);
  });

  it("offers every verdict when the pair has paths under another one", async () => {
    const u = userEvent.setup();
    testPathsOpen(`${PAGE}?source=${e(testPathsMailer)}&destination=${e(testPathsDb)}&verdict=allow`);
    await see("No path from mailer to db matches the verdict filter.");
    lacks(HINT);
    await u.click(testPathsAction("Show every verdict")!);
    await testPathsLoaded(2);
    expect(testPathsUrl(where()).searchParams.has("verdict")).toBe(false);
    await act(async () => nav.go(-1));
    expect(where()).toContain("verdict=allow");
  });

  it("says Suiro computes no paths between the pair", async () => {
    testPathsOpen(`${PAGE}?source=link-local&destination=${e(testPathsDb)}`);
    await see("Suiro computes no paths from link-local to db.");
    lacks(HINT);
    lacks("No paths match these filters.");
  });

  it("counts an endpoint's rows as loaded, without a bar", async () => {
    testPathsOpen(`${PAGE}?endpoint=${e(testPathsDb)}`);
    await testPathsLoaded(22);
    testPathsSee("22 paths");
    expect(bar()).toBeNull();
    testPathsButton("Endpoint (either end): db");
  });
});
