import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { apiGet } from "../src/api/client";
import { scenarios } from "../src/mocks/handlers";

type Fx = { request: { method: string; url: string }; body: unknown };

const fixtures = Object.values(
  import.meta.glob<Fx>(["../src/mocks/fixtures/*.json", "!../src/mocks/fixtures/index.json"], { eager: true, import: "default" }),
);

const server = setupServer(...scenarios.default!);
beforeAll(() => server.listen());
afterEach(() => vi.restoreAllMocks());
afterAll(() => server.close());

async function rejection(p: Promise<unknown>): Promise<unknown> {
  try {
    await p;
  } catch (e) {
    return e;
  }
  throw new Error("expected rejection");
}

describe("mock mode answers only what was recorded", () => {
  it("rejects a detail request whose query matches no fixture", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const e = await rejection(
      apiGet("/api/v1/analyses/1/paths/detail", {
        source: "nowhere",
        destination: "k8s:apps/Deployment/data/db",
        ports: "tcp/0-65535",
      }),
    );
    expect(e).toEqual({ kind: "unreachable" });
  });

  it("rejects a paths request with a query no fixture recorded", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    const e = await rejection(
      apiGet("/api/v1/analyses/1/paths", { limit: 1000, namespace: "analytics", verdict: "deny" }),
    );
    expect(e).toEqual({ kind: "unreachable" });
  });

  it("answers a request equal to a recorded detail url with its body", async () => {
    const fx = fixtures.find((f) => f.request.url.includes("/analyses/1/paths/detail?"))!;
    const u = new URL(fx.request.url, "http://x");
    const q: Record<string, string> = {};
    u.searchParams.forEach((v, k) => (q[k] = v));
    expect(await apiGet(u.pathname, q)).toEqual(fx.body);
  });

  it("answers a recorded url without a query", async () => {
    const fx = fixtures.find((f) => f.request.url === "/api/v1/analyses/2")!;
    expect(await apiGet("/api/v1/analyses/2")).toEqual(fx.body);
  });
});

describe.each(Object.keys(scenarios))("scenario %s: unrecorded requests", (name) => {
  beforeEach(() => server.resetHandlers(...scenarios[name]!));
  afterEach(() => server.resetHandlers(...scenarios.default!));

  const unrecorded: [string, string, Record<string, string | number> | undefined][] = [
    ["a path no fixture recorded", "/api/v1/never-recorded", undefined],
    ["a recorded path with an extra query key", "/api/v1/analyses/2", { suiro_extra_key: "1" }],
    ["a paths request with an unrecorded query", "/api/v1/analyses/1/paths", { limit: 7777, extra: "x" }],
  ];

  it.each(unrecorded)("answers %s with a network error", async (_label, path, query) => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    expect(await rejection(apiGet(path, query))).toEqual({ kind: "unreachable" });
  });
});

describe("scenario new-analysis", () => {
  afterEach(() => server.resetHandlers(...scenarios.default!));

  it("answers the environment list with a newer baseline once 8 s have passed", async () => {
    // A fresh module gives the scenario its own swap clock, which starts at this test's first request.
    vi.resetModules();
    const fresh = await import("../src/mocks/handlers");
    const start = Date.now();
    const now = vi.spyOn(Date, "now").mockReturnValue(start);
    server.resetHandlers(...fresh.scenarios["new-analysis"]!);
    const baselineOf = async () => {
      const list = (await apiGet("/api/v1/environments")) as { items: { name: string; baseline: { id: number } }[] };
      return list.items.find((e) => e.name === "cluster-namespaces")?.baseline.id;
    };
    expect(await baselineOf()).toBe(1);
    now.mockReturnValue(start + 7_000);
    expect(await baselineOf()).toBe(1);
    now.mockReturnValue(start + 9_000);
    expect(await baselineOf()).toBe(4);
  });
});
