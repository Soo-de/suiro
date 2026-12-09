import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { apiGet, REQUEST_TIMEOUT_MS } from "../src/api/client";
import { isApiError } from "../src/api/errors";

const fetchMock = vi.fn();

function respond(status: number, contentType: string | null, body: string): Response {
  const headers = contentType ? { "content-type": contentType } : undefined;
  return new Response(body, { status, headers });
}

async function rejection(p: Promise<unknown>): Promise<unknown> {
  try {
    await p;
  } catch (e) {
    return e;
  }
  throw new Error("expected rejection");
}

beforeEach(() => {
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("apiGet", () => {
  it("resolves with the parsed body on 200 and sends Accept: application/json", async () => {
    fetchMock.mockResolvedValue(respond(200, "application/json", '{"items":[1]}'));
    await expect(apiGet("/api/v1/environments")).resolves.toEqual({ items: [1] });
    const [url, init] = fetchMock.mock.calls[0] as [unknown, RequestInit | undefined];
    const target = url instanceof Request ? url.url : String(url);
    expect(target).toContain("/api/v1/environments");
    const accept = url instanceof Request ? url.headers.get("accept") : new Headers(init?.headers).get("accept");
    expect(accept).toBe("application/json");
  });

  it("drops undefined query values and encodes the rest", async () => {
    fetchMock.mockResolvedValue(respond(200, "application/json", "{}"));
    await apiGet("/api/v1/analyses/1/paths", { namespace: "a b", limit: 5, source: undefined, q: "x&y=z/é" });
    const [url] = fetchMock.mock.calls[0] as [unknown];
    const target = url instanceof Request ? url.url : String(url);
    const u = new URL(target, "http://localhost");
    expect(u.pathname).toBe("/api/v1/analyses/1/paths");
    expect(u.searchParams.get("namespace")).toBe("a b");
    expect(u.searchParams.get("limit")).toBe("5");
    expect(u.searchParams.has("source")).toBe(false);
    expect(u.searchParams.get("q")).toBe("x&y=z/é");
    expect([...u.searchParams.keys()].sort()).toEqual(["limit", "namespace", "q"]);
    expect(target).not.toContain("undefined");
    expect(target).not.toContain("a b");
  });

  it("maps 404 problem+json to an http error carrying the problem", async () => {
    const problem = { type: "about:blank", title: "Not Found", status: 404, detail: "no", code: "analysis-not-found" };
    fetchMock.mockResolvedValue(respond(404, "application/problem+json", JSON.stringify(problem)));
    const e = await rejection(apiGet("/api/v1/analyses/9"));
    expect(isApiError(e)).toBe(true);
    expect(e).toMatchObject({ kind: "http", status: 404, problem: { code: "analysis-not-found" } });
  });

  it("maps 500 problem+json to an http error", async () => {
    fetchMock.mockResolvedValue(respond(500, "application/problem+json; charset=utf-8", JSON.stringify({ status: 500, code: "internal-error" })));
    const e = await rejection(apiGet("/api/v1/environments"));
    expect(e).toMatchObject({ kind: "http", status: 500, problem: { code: "internal-error" } });
  });

  it("maps 500 text/plain to an http error without a problem", async () => {
    fetchMock.mockResolvedValue(respond(500, "text/plain", "boom"));
    const e = (await rejection(apiGet("/api/v1/environments"))) as { kind: string; status: number; problem?: unknown };
    expect(e.kind).toBe("http");
    expect(e.status).toBe(500);
    expect(e.problem).toBeUndefined();
  });

  it.each([502, 503, 504])("maps %i without a problem body to unreachable", async (status) => {
    fetchMock.mockResolvedValue(respond(status, "text/plain", "gateway"));
    const e = await rejection(apiGet("/api/v1/environments"));
    expect(e).toEqual({ kind: "unreachable" });
  });

  it("keeps 503 problem+json as an http error", async () => {
    fetchMock.mockResolvedValue(respond(503, "application/problem+json", JSON.stringify({ status: 503, code: "x" })));
    const e = await rejection(apiGet("/api/v1/environments"));
    expect(e).toMatchObject({ kind: "http", status: 503, problem: { code: "x" } });
  });

  it("maps a rejected fetch to unreachable", async () => {
    fetchMock.mockRejectedValue(new TypeError("Failed to fetch"));
    const e = await rejection(apiGet("/api/v1/environments"));
    expect(e).toEqual({ kind: "unreachable" });
    expect(isApiError(e)).toBe(true);
  });

  it("times out a never-resolving fetch after REQUEST_TIMEOUT_MS as unreachable", async () => {
    expect(REQUEST_TIMEOUT_MS).toBe(15000);
    vi.useFakeTimers();
    fetchMock.mockImplementation((_u: unknown, init?: RequestInit) =>
      new Promise((_res, rej) => {
        init?.signal?.addEventListener("abort", () => rej(init.signal?.reason ?? new DOMException("aborted", "AbortError")));
      }),
    );
    const p = rejection(apiGet("/api/v1/environments"));
    await vi.advanceTimersByTimeAsync(REQUEST_TIMEOUT_MS + 1000);
    expect(await p).toEqual({ kind: "unreachable" });
  });
});

describe("isApiError", () => {
  it("accepts the two shapes and rejects others", () => {
    expect(isApiError({ kind: "unreachable" })).toBe(true);
    expect(isApiError({ kind: "http", status: 404 })).toBe(true);
    expect(isApiError(new Error("x"))).toBe(false);
    expect(isApiError(null)).toBe(false);
    expect(isApiError("unreachable")).toBe(false);
    expect(isApiError({ kind: "other" })).toBe(false);
  });
});
