import "@testing-library/jest-dom/vitest";
import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { formatPorts } from "../src/lib/ports";
import { formatWhen } from "../src/lib/time";
import { VERDICT_DEFINITION } from "../src/lib/verdict";
import { fakeClock } from "./environments-helpers";
import { testOverviewH1, testOverviewHas } from "./overview-helpers";
import {
  testPathsAll,
  testPathsCellText,
  testPathsCells,
  testPathsDb,
  testPathsKeyOf,
  testPathsLoaded,
  testPathsNS4,
  testPathsOpen,
  testPathsQuery,
  testPathsReader,
  testPathsScratch,
  testPathsSee,
  testPathsSetup,
  testPathsTable,
} from "./paths-helpers";

const api = testPathsSetup();

describe("the list", () => {
  it("shows the title, the meta and asks once for the summary and the paths", async () => {
    fakeClock(new Date(2026, 11, 10, 12, 0, 0));
    testPathsOpen();
    await testPathsLoaded(64);
    expect(testOverviewH1("Paths")).toBeInTheDocument();
    testOverviewHas("from " + formatWhen("2026-12-09T15:55:32.736971Z", new Date()));
    expect(api.summaries()).toEqual(["/api/v1/analyses/1"]);
    expect(api.lists()).toHaveLength(1);
    expect(testPathsQuery(api.lists()[0]!)).toBe("limit=200&" + testPathsNS4);
    expect(api.sources()).toEqual([]);
  });

  it("shows the count with the bar and four legend links, and no Load more", async () => {
    testPathsOpen();
    await testPathsLoaded(64);
    testPathsSee("64 paths");
    expect(screen.getByRole("img", { name: "Paths: 56 allow, 6 deny, 0 placement, 2 unknown" })).toBeInTheDocument();
    for (const [name, v] of [["56 allow", "allow"], ["6 deny", "deny"], ["0 placement", "placement"], ["2 unknown", "unknown"]]) {
      expect(screen.getByRole("link", { name: name! })).toHaveAttribute(
        "href",
        "/e/cluster-namespaces/paths?verdict=" + v,
      );
    }
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
  });

  it("is a table of five columns with the rows in server order", async () => {
    testPathsOpen();
    const rows = await testPathsLoaded(64);
    const headers = within(testPathsTable()).getAllByRole("columnheader").map((h) => h.textContent?.trim());
    expect(headers).toEqual(["Source", "Destination", "Destination port", "Verdict", "Why"]);
    const got = rows.map((r) => {
      const c = testPathsCells(r);
      return [testPathsKeyOf(c[0]!), testPathsKeyOf(c[1]!), testPathsCellText(r, 2)];
    });
    expect(got).toEqual(testPathsAll().map((p) => [p.key.source, p.key.destination, formatPorts(p.key.ports)]));
  });

  it("shows each cell of a row", async () => {
    testPathsOpen();
    const rows = await testPathsLoaded(64);
    const first = testPathsCells(rows[0]!);
    expect(testPathsKeyOf(first[0]!)).toBe("external-private");
    expect(testPathsKeyOf(first[1]!)).toBe(testPathsReader);
    expect(testPathsCellText(rows[0]!, 2)).toBe("tcp/0-65535");
    expect(testPathsCellText(rows[0]!, 3)).toBe("Allow");
    expect(first[3]!.querySelector(`[title="${VERDICT_DEFINITION.allow}"]`)).not.toBeNull();
    expect(testPathsCellText(rows[0]!, 4)).toBe("");
    for (const i of [58, 59]) {
      const c = testPathsCells(rows[i]!);
      expect(testPathsKeyOf(c[0]!)).toBe(testPathsScratch);
      expect(testPathsKeyOf(c[1]!)).toBe(testPathsDb);
      expect(testPathsCellText(rows[i]!, 3)).toBe("Unknown");
      expect(testPathsCellText(rows[i]!, 4)).toContain("Namespacelabelsunknown");
    }
  });

  it("makes each Source cell a link to the row's path", async () => {
    testPathsOpen();
    const rows = await testPathsLoaded(64);
    for (const r of rows) expect(testPathsCells(r)[0]!.querySelector("a.paths-link[data-path]")).not.toBeNull();
    const a = testPathsCells(rows[2]!)[0]!.querySelector("a")!;
    expect(a.getAttribute("data-path")).toBe(`external-private → ${testPathsDb} : tcp/0-65535`);
    // The hidden tail names the other end and the ports, so the link alone says which path it opens.
    expect(a.textContent).toMatch(/to .+, tcp\/0-65535/);
  });
});
