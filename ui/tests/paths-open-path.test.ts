import { describe, expect, it } from "vitest";
import { isOpenPathKey, openPathChanges, pathRef, pathRefText, readOpenPath } from "../src/lib/open-path";
import { keepPathFilters } from "../src/lib/path-filter";
import { mergeParams } from "../src/lib/use-url-params";
import { pathKeyText } from "../src/pages/paths/model";

const testPathsRef = { source: "external-private", destination: "k8s:apps/Deployment/data/db", ports: "tcp/0-65535" };
const testPathsKey = {
  source: testPathsRef.source,
  destination: testPathsRef.destination,
  ports: { protocol: "tcp", from: 0, to: 65535 },
};
const testPathsParams = (pairs: [string, string][]) => new URLSearchParams(pairs);
const testPathsValid: [string, string][] = [
  ["path.source", testPathsRef.source],
  ["path.destination", testPathsRef.destination],
  ["path.ports", testPathsRef.ports],
];

describe("isOpenPathKey", () => {
  it.each(["path.source", "path.destination", "path.ports", "panel"])("is true for %s", (k) => {
    expect(isOpenPathKey(k)).toBe(true);
  });
  it.each(["source", "destination", "ports", "path", "path.verdict", "x"])("is false for %s", (k) => {
    expect(isOpenPathKey(k)).toBe(false);
  });
});

describe("path refs", () => {
  it("formats the ports and reads as one line", () => {
    expect(pathRef(testPathsKey)).toEqual(testPathsRef);
    expect(pathRefText(testPathsRef)).toBe("external-private → k8s:apps/Deployment/data/db : tcp/0-65535");
    expect(pathKeyText(testPathsKey)).toBe(pathRefText(pathRef(testPathsKey)));
  });
});

describe("readOpenPath", () => {
  it("reads three valid keys", () => {
    expect(readOpenPath(testPathsParams([...testPathsValid, ["verdict", "deny"]]))).toEqual({
      path: testPathsRef,
      ignored: [],
    });
  });

  it("finds nothing and ignores nothing without path keys", () => {
    const got = readOpenPath(testPathsParams([["panel", "info"], ["source", "a"]]));
    expect(got.path).toBeUndefined();
    expect(got.ignored).toEqual([]);
  });

  it.each<[string, [string, string][], string[]]>([
    ["a missing key", [["path.source", "a"], ["path.ports", "tcp/80"]], ["path.source=a", "path.ports=tcp/80"]],
    [
      "an empty value",
      [["path.destination", ""], ["path.source", "a"], ["path.ports", "tcp/80"]],
      ["path.destination=", "path.source=a", "path.ports=tcp/80"],
    ],
    [
      "a repeated key",
      [["path.source", "a"], ["path.destination", "b"], ["path.ports", "tcp/80"], ["path.source", "c"]],
      ["path.source=a", "path.destination=b", "path.ports=tcp/80", "path.source=c"],
    ],
    [
      "an invalid range",
      [["path.source", "a"], ["x", "1"], ["path.destination", "b"], ["path.ports", "tcp/5-5"]],
      ["path.source=a", "path.destination=b", "path.ports=tcp/5-5"],
    ],
  ])("opens nothing with %s and lists every path entry in URL order", (_t, pairs, ignored) => {
    const got = readOpenPath(testPathsParams(pairs));
    expect(got.path).toBeUndefined();
    expect(got.ignored).toEqual(ignored);
  });
});

describe("openPathChanges", () => {
  const start = () => testPathsParams([["verdict", "deny"], ["panel", "info"], ...testPathsValid]);

  it("sets the three keys and removes panel", () => {
    const next = { source: "internet", destination: "link-local", ports: "udp/53" };
    const got = mergeParams(start(), openPathChanges(next));
    expect(readOpenPath(got).path).toEqual(next);
    expect(got.has("panel")).toBe(false);
    expect(got.get("verdict")).toBe("deny");
  });

  it("removes all four for no path", () => {
    expect(mergeParams(start(), openPathChanges(undefined)).toString()).toBe("verdict=deny");
  });
});

describe("keepPathFilters with an open path", () => {
  it("keeps filters, path keys and panel and drops x", () => {
    const pairs: [string, string][] = [["ports", "tcp/1"], ...testPathsValid, ["panel", "info"], ["x", "1"]];
    const got = new URLSearchParams(keepPathFilters("?" + testPathsParams(pairs).toString()));
    expect([...got]).toEqual(pairs.slice(0, -1));
  });
});
