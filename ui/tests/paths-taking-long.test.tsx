import "@testing-library/jest-dom/vitest";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { advance, fakeClock, fixture, until } from "./environments-helpers";
import {
  fakePathsGate,
  fakePathsOn,
  fakePathsReply,
  testPathsBusy,
  testPathsLine,
  testPathsOpen,
  testPathsQueryButton,
  testPathsQueryTable,
  testPathsRows,
  testPathsSetup,
} from "./paths-helpers";

const api = testPathsSetup();
const LINE = "This is taking longer than usual.";
const line = () => screen.queryAllByRole("status").find((e) => e.textContent?.includes(LINE)) ?? null;
const filters = () => testPathsQueryButton(/^Source: /);
const loadedRows = () => testPathsLine("64 paths") !== null && testPathsQueryTable() !== null && testPathsBusy() === null;
/** True when some container under the busy region holds exactly `n` like rows. */
function testPathsSkeletonRows(n: number): boolean {
  const roots = Array.from(document.querySelectorAll('[aria-busy="true"], [class*="skeleton"]'));
  return roots.some((root) =>
    [root, ...Array.from(root.querySelectorAll("*"))].some((el) => {
      const kids = Array.from(el.children);
      const same = new Map<string, number>();
      for (const k of kids) same.set(k.tagName + k.className, (same.get(k.tagName + k.className) ?? 0) + 1);
      return [...same.values()].includes(n);
    }),
  );
}

describe("taking long", () => {
  it("shows after 10 s of loading and goes when the rows arrive", async () => {
    fakeClock();
    api.use("very-slow");
    testPathsOpen();
    await advance(9_800);
    expect(line()).toBeNull();
    await advance(400);
    expect(line()).not.toBeNull();
    // List, then summary (24 s): filters are up while the rows are still skeletons.
    await advance(16_000);
    await until(() => expect(filters()).not.toBeNull(), 1_000);
    expect(testPathsBusy()).not.toBeNull();
    expect(line()).not.toBeNull();
    await advance(12_000);
    await until(() => expect(loadedRows()).toBe(true), 2_000);
    expect(line()).toBeNull();
    await advance(15_000);
    expect(line()).toBeNull();
  });

  it("counts from mount across the list, the summary and the first page", async () => {
    fakeClock();
    const list = fakePathsGate();
    const summary = fakePathsGate();
    const paths = fakePathsGate();
    api.server.use(
      fakePathsOn("/api/v1/environments", async () => {
        await list.wait;
        return fakePathsReply(fixture("environments"));
      }),
      fakePathsOn("/api/v1/analyses/1", async () => {
        await summary.wait;
        return fakePathsReply(fixture("analysis-1"));
      }),
      fakePathsOn("/api/v1/analyses/1/paths", async () => {
        await paths.wait;
        return fakePathsReply(fixture("paths-1-page"));
      }),
    );
    testPathsOpen();
    await advance(4_000);
    list.open();
    await until(() => expect(api.summaries()).toHaveLength(1), 1_000);
    await advance(3_000);
    summary.open();
    await until(() => expect(api.lists()).toHaveLength(1), 1_000);
    expect(line()).toBeNull();
    await advance(3_500);
    expect(line()).not.toBeNull();
    paths.open();
    await until(() => expect(loadedRows()).toBe(true), 2_000);
    expect(line()).toBeNull();
  });

  it("starts as a skeleton without filters or the line, then 8 skeleton rows under the filters", async () => {
    fakeClock();
    api.use("slow");
    testPathsOpen();
    await advance(100);
    expect(testPathsBusy()).not.toBeNull();
    expect(filters()).toBeNull();
    expect(line()).toBeNull();
    // The list (2 s) and the summary (4 s) are in; the first page is not.
    await advance(4_400);
    await until(() => expect(filters()).not.toBeNull(), 500);
    expect(testPathsSkeletonRows(8)).toBe(true);
    if (testPathsQueryTable()) expect(testPathsRows().length === 0 || testPathsRows().length === 8).toBe(true);
    expect(line()).toBeNull();
    await advance(2_500);
    await until(() => expect(loadedRows()).toBe(true), 2_000);
  });
});
