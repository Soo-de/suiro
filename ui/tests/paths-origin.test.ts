import { describe, expect, it } from "vitest";
import type { AnalysisSummary, Origin } from "../src/api/types";
import { fileUrl, originText } from "../src/lib/origin";

type Source = Parameters<typeof fileUrl>[2];

const REV = "3f9c2a7d1b8e4c6a9d05f1e2b7a4c8d9e0f12a34";
const testPathsSummary = (revision?: string): AnalysisSummary =>
  ({
    inputs: [
      { key: { source: "other/app" }, digest: "sha256:1", revision: "0000000000000000000000000000000000000000" },
      { key: { source: "shop/app" }, digest: "sha256:0", ...(revision ? { revision } : {}) },
    ],
  }) as unknown as AnalysisSummary;
const fakePathsSource = (repoURL: string, render = "plain"): Source =>
  ({ id: "shop/app", repoURL, render }) as unknown as Source;
const testPathsOrigin: Origin = { source: "shop/app", file: "apps/a b/net#1.yaml", line: 7 };
const testPathsBlob = `https://github.com/example/shop/blob/${REV}/apps/a%20b/net%231.yaml`;
const url = (repo: string, render?: string, origin = testPathsOrigin, summary = testPathsSummary(REV)) =>
  fileUrl(origin, summary, fakePathsSource(repo, render));

describe("originText", () => {
  it.each<[string, Origin | undefined, string | undefined]>([
    ["file and line", { source: "a/b", file: "m.yaml", line: 3 }, "m.yaml:3"],
    ["file only", { source: "a/b", file: "m.yaml" }, "m.yaml"],
    ["no file", { source: "a/b" }, undefined],
    ["no origin", undefined, undefined],
  ])("%s", (_t, origin, want) => {
    expect(originText(origin)).toBe(want);
  });
});

describe("fileUrl", () => {
  it("links the commit, the encoded path and the line, using the revision of the origin's source", () => {
    expect(url("https://github.com/example/shop")).toBe(testPathsBlob + "#L7");
  });

  it.each(["https://github.com/example/shop.git", "https://github.com/example/shop/", "https://github.com/example/shop.git/"])(
    "strips the tail of %s",
    (repo) => {
      expect(url(repo)).toBe(testPathsBlob + "#L7");
    },
  );

  it("adds no line without one", () => {
    expect(url("https://github.com/example/shop", "plain", { source: "shop/app", file: testPathsOrigin.file! })).toBe(
      testPathsBlob,
    );
  });

  it.each(["helm", "kustomize"])("adds no #L to a %s source", (render) => {
    expect(url("https://github.com/example/shop", render)).toBe(testPathsBlob);
  });

  it.each([
    "https://gitlab.com/example/shop",
    "http://github.com/example/shop",
    "git@github.com:example/shop.git",
    "https://github.com/example",
    "https://github.com/example/shop/tree/main",
  ])("has none for %s", (repo) => {
    expect(url(repo)).toBeUndefined();
  });

  it("has none without a revision, a source or a file", () => {
    expect(url("https://github.com/example/shop", "plain", testPathsOrigin, testPathsSummary())).toBeUndefined();
    expect(fileUrl(testPathsOrigin, testPathsSummary(REV), undefined)).toBeUndefined();
    expect(url("https://github.com/example/shop", "plain", { source: "shop/app" })).toBeUndefined();
    expect(url("https://github.com/example/shop", "plain", { source: "missing/app", file: "m.yaml" })).toBeUndefined();
    expect(fileUrl(undefined, testPathsSummary(REV), fakePathsSource("https://github.com/example/shop"))).toBeUndefined();
  });
});
