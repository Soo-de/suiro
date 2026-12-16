import { describe, expect, it } from "vitest";
import { environmentPath, pageOf } from "../src/shell/navigation";

describe("environmentPath", () => {
  it.each([
    ["lab", "/e/lab"],
    ["a b", "/e/a%20b"],
    ["a/b", "/e/a%2Fb"],
    ["a?b#c%d", "/e/a%3Fb%23c%25d"],
    ["üretim", "/e/%C3%BCretim"],
    ["paths", "/e/paths"],
  ])("%j -> %s", (name, want) => {
    expect(environmentPath(name)).toBe(want);
  });

  it.each([
    ["lab", "/e/lab/paths"],
    ["a b", "/e/a%20b/paths"],
    ["a/b", "/e/a%2Fb/paths"],
    ["paths", "/e/paths/paths"],
  ])("%j with the paths page -> %s", (name, want) => {
    expect(environmentPath(name, "paths")).toBe(want);
  });
});

describe("pageOf", () => {
  it.each(["/e/x/paths", "/e/x/paths/", "/e/a%20b/paths", "/e/a%2Fb/paths", "/e/paths/paths"])(
    "%s is the paths page",
    (pathname) => {
      expect(pageOf(pathname)).toBe("paths");
    },
  );

  it.each([
    "/",
    "/e",
    "/e/x",
    "/e/x/",
    "/e/x/nope",
    "/e/paths",
    "/e/x/paths/more",
    "/e/x/pathsx",
    "/e/x/y/paths",
    "/paths",
    "/settings/x/paths",
  ])("%s has no page", (pathname) => {
    expect(pageOf(pathname)).toBeUndefined();
  });

  it("reads back what environmentPath builds", () => {
    expect(pageOf(environmentPath("a b/c", "paths"))).toBe("paths");
    expect(pageOf(environmentPath("a b/c"))).toBeUndefined();
  });
});
