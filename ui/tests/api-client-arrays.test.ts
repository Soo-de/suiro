import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { apiGet } from "../src/api/client";

const fetchMock = vi.fn();

beforeEach(() => {
  fetchMock.mockReset();
  fetchMock.mockImplementation(
    async () => new Response("{}", { status: 200, headers: { "content-type": "application/json" } }),
  );
  vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => {
  vi.unstubAllGlobals();
});

type TestSharedQuery = Parameters<typeof apiGet>[1];

async function testSharedRequested(query: TestSharedQuery): Promise<URL> {
  await apiGet("/api/v1/analyses/1/paths", query);
  expect(fetchMock).toHaveBeenCalledTimes(1);
  const [url] = fetchMock.mock.calls[0] as [unknown];
  return new URL(url instanceof Request ? url.url : String(url), "http://localhost");
}

describe("apiGet with array query values", () => {
  it("repeats the key per element, in order, and adds nothing for an empty array", async () => {
    const u = await testSharedRequested({ namespace: ["a b", "c"], verdict: [], limit: 200 });
    expect(u.pathname).toBe("/api/v1/analyses/1/paths");
    expect(u.search).toBe("?namespace=a+b&namespace=c&limit=200");
  });

  it("keeps the given order and repeated elements", async () => {
    const u = await testSharedRequested({ verdict: ["Unknown", "Allow", "Unknown"] });
    expect(u.searchParams.getAll("verdict")).toEqual(["Unknown", "Allow", "Unknown"]);
  });

  it("sends a one-element array as one key", async () => {
    const u = await testSharedRequested({ namespace: ["shop"] });
    expect(u.search).toBe("?namespace=shop");
  });

  it("encodes each element on its own, never joining them", async () => {
    const values = ["x&y=z", "é/ü", "a,b", ""];
    const u = await testSharedRequested({ q: values });
    expect(u.searchParams.getAll("q")).toEqual(values);
    expect([...u.searchParams.keys()]).toEqual(["q", "q", "q", "q"]);
  });

  it("adds no query at all when only empty arrays and undefined are given", async () => {
    const u = await testSharedRequested({ verdict: [], source: undefined });
    expect(u.search).toBe("");
  });

  it("sends strings and numbers once, as before, and drops undefined", async () => {
    const u = await testSharedRequested({ namespace: "a b", limit: 0, source: undefined, q: "x&y" });
    expect(u.search).toBe("?namespace=a+b&limit=0&q=x%26y");
  });
});
