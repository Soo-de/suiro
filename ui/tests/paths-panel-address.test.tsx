import "@testing-library/jest-dom/vitest";
import { act, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { nav, until, where } from "./environments-helpers";
import { testOverviewHas, testOverviewLacks } from "./overview-helpers";
import {
  fakePathsFiltering,
  testPathsAt,
  testPathsButton,
  testPathsDb,
  testPathsLoaded,
  testPathsOpen,
  testPathsPanel,
  testPathsPanelHeading,
  testPathsQuery,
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
const ALLOW = testPathsRef(testPathsReader, testPathsDb);
const go = async (delta: number) => act(async () => nav.go(delta));
const params = () => testPathsUrl(where()).searchParams;
const openPath = () => [params().get("path.source"), params().get("path.destination"), params().get("path.ports")];
const tab = (name: string) => within(testPathsPanel()).getByRole("link", { name });
const heading = (name: string) => until(() => testPathsPanelHeading(name));

async function open(path = PAGE + "?verdict=deny&verdict=allow") {
  api.server.use(fakePathsFiltering());
  testPathsOpen(path);
  await testPathsLoaded(62);
  return userEvent.setup();
}

describe("the open path in the address", () => {
  it("opens, changes, switches tab and closes in one history entry each, filters kept", async () => {
    const u = await open();
    const start = where();
    await u.click(testPathsRowLink(DENY));
    expect(openPath()).toEqual(["external-private", testPathsDb, "tcp/0-65535"]);
    expect(params().getAll("verdict")).toEqual(["deny", "allow"]);
    await heading("external-private → db");
    const first = where();

    await u.click(testPathsRowLink(ALLOW));
    expect(openPath()).toEqual([testPathsReader, testPathsDb, "tcp/0-65535"]);
    await heading("reader → db");
    const second = where();

    await u.click(tab("Info"));
    expect(params().get("panel")).toBe("info");
    expect(openPath()).toEqual([testPathsReader, testPathsDb, "tcp/0-65535"]);
    const third = where();

    await u.click(testPathsButton("Close panel"));
    expect(testPathsQueryPanel()).toBeNull();
    expect([...params().keys()]).toEqual(["verdict", "verdict"]);

    const details = api.details().length;
    const lists = api.lists().length;
    expect(details).toBe(2);
    for (const want of [third, second, first, start]) {
      await go(-1);
      expect(where()).toBe(want);
    }
    expect(testPathsQueryPanel()).toBeNull();
    await go(1);
    await heading("external-private → db");
    await go(1);
    await heading("reader → db");
    expect(api.details()).toHaveLength(details);
    expect(api.lists()).toHaveLength(lists);
  });

  it("asks for the detail with exactly source, destination and ports", async () => {
    testPathsOpen(testPathsAt("external-private", testPathsDb));
    await until(() => expect(api.details()).toHaveLength(1));
    expect(testPathsUrl(api.details()[0]!).pathname).toBe("/api/v1/analyses/1/paths/detail");
    expect(testPathsQuery(api.details()[0]!)).toBe(
      `destination=${testPathsDb}&ports=tcp/0-65535&source=external-private`,
    );
  });

  it("keeps the open path through Clear filters and a filter change", async () => {
    const u = await open(testPathsAt("external-private", testPathsDb, undefined, undefined, "&verdict=deny&verdict=allow"));
    await heading("external-private → db");
    await u.click(screen.getByRole("link", { name: /allow$/ }));
    expect(openPath()).toEqual(["external-private", testPathsDb, "tcp/0-65535"]);
    await u.click(testPathsButton("Clear filters"));
    expect(params().has("verdict")).toBe(false);
    expect(openPath()).toEqual(["external-private", testPathsDb, "tcp/0-65535"]);
    expect(testPathsPanelHeading("external-private → db")).toBeInTheDocument();
  });

  it.each<[string, string, string]>([
    ["a missing key", "path.source=external-private&path.ports=tcp%2F80", "path.source=external-private, path.ports=tcp/80"],
    [
      "an empty value",
      "path.source=external-private&path.destination=&path.ports=tcp%2F80",
      "path.source=external-private, path.destination=, path.ports=tcp/80",
    ],
    [
      "a repeated key",
      "path.source=a&path.source=b&path.destination=c&path.ports=tcp%2F80",
      "path.source=a, path.source=b, path.destination=c, path.ports=tcp/80",
    ],
    [
      "an invalid range",
      "path.source=a&path.destination=b&path.ports=tcp%2F5-5",
      "path.source=a, path.destination=b, path.ports=tcp/5-5",
    ],
  ])("opens nothing with %s and notes it", async (_t, search, listed) => {
    testPathsOpen(`${PAGE}?${search}`);
    await testPathsLoaded(64);
    expect(testPathsQueryPanel()).toBeNull();
    expect(api.details()).toEqual([]);
    testOverviewHas("Ignored invalid filters from the address: " + listed);
  });

  it("treats another panel value as Details without a note", async () => {
    testPathsOpen(testPathsAt("external-private", testPathsDb, undefined, undefined, "&panel=other"));
    await heading("external-private → db");
    expect(tab("Details")).toHaveAttribute("aria-current", "true");
    expect(testOverviewLacks("Ignored")).toBe(true);
  });
});
