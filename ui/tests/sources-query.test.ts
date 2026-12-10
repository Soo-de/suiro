import { QueryObserver } from "@tanstack/react-query";
import { HttpResponse, http } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { SOURCES_POLL_MS, sourcesKey, sourcesQuery } from "../src/api/queries";
import { createQueryClient } from "../src/api/query";
import type { AnalysisProblem, Finding, RegisteredSource, SourceList, SourceState } from "../src/api/types";

const state: SourceState = "connected";
const source: RegisteredSource = {
  id: "data/orders-db",
  team: "data",
  application: "orders-db",
  repoURL: "https://github.com/acme/lab",
  path: "deploy/orders-db",
  targetRevision: "main",
  render: "plain",
  namespace: "data",
  state,
  revision: "53f886dff7f369e5f72e1988a46f7dfbd1def03e",
  readAt: "2026-12-08T09:13:52Z",
};
const list: SourceList = { items: [source] };
// Compile-time only: the other aliases exist.
export type Aliases = [Finding, AnalysisProblem];

let paths: string[] = [];
const server = setupServer();
beforeAll(() => server.listen());
beforeEach(() => {
  paths = [];
  server.use(
    http.get("*/api/v1/environments/:environment/sources", ({ request }) => {
      paths.push(new URL(request.url).pathname);
      return HttpResponse.json(list);
    }),
  );
});
afterEach(() => {
  server.resetHandlers();
  vi.useRealTimers();
});
afterAll(() => server.close());

async function rejection(p: Promise<unknown>): Promise<unknown> {
  try {
    await p;
  } catch (e) {
    return e;
  }
  throw new Error("expected rejection");
}

describe("sources query", () => {
  it("polls every 5 seconds when a caller asks for it", () => {
    expect(SOURCES_POLL_MS).toBe(5000);
  });

  it("is keyed by environment", () => {
    expect(sourcesKey("kinds")).toEqual(["sources", "kinds"]);
    expect(sourcesQuery("kinds").queryKey).toEqual(["sources", "kinds"]);
    expect(sourcesQuery("a b/c").queryKey).toEqual(["sources", "a b/c"]);
  });

  it("carries no refetchInterval", () => {
    expect((sourcesQuery("kinds") as { refetchInterval?: unknown }).refetchInterval).toBeUndefined();
  });

  it("resolves with the SourceList the server sends", async () => {
    await expect(createQueryClient().fetchQuery(sourcesQuery("kinds"))).resolves.toEqual(list);
    expect(paths).toEqual(["/api/v1/environments/kinds/sources"]);
  });

  it("encodes the environment name in the URL", async () => {
    await createQueryClient().fetchQuery(sourcesQuery("my env/blue?x#y"));
    expect(paths).toEqual(["/api/v1/environments/my%20env%2Fblue%3Fx%23y/sources"]);
  });

  it("requests once for concurrent readers of one key and separately per environment", async () => {
    const client = createQueryClient();
    await Promise.all([
      client.fetchQuery(sourcesQuery("kinds")),
      client.fetchQuery(sourcesQuery("kinds")),
      client.fetchQuery(sourcesQuery("expectations")),
    ]);
    expect([...paths].sort()).toEqual([
      "/api/v1/environments/expectations/sources",
      "/api/v1/environments/kinds/sources",
    ]);
  });

  it("does not poll on its own", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    const client = createQueryClient();
    const observer = new QueryObserver(client, sourcesQuery("kinds"));
    const unsubscribe = observer.subscribe(() => {});
    try {
      await vi.waitFor(() => expect(observer.getCurrentResult().data).toEqual(list));
      await vi.advanceTimersByTimeAsync(SOURCES_POLL_MS * 20);
      expect(paths).toHaveLength(1);
    } finally {
      unsubscribe();
      client.clear();
    }
  });

  it("rejects a 404 problem as an http ApiError", async () => {
    const problem = {
      type: "about:blank",
      title: "Not Found",
      status: 404,
      detail: 'There is no environment "qa-old".',
      code: "environment-not-found",
    };
    server.use(
      http.get("*/api/v1/environments/:environment/sources", () =>
        HttpResponse.json(problem, { status: 404, headers: { "content-type": "application/problem+json" } }),
      ),
    );
    const e = await rejection(createQueryClient().fetchQuery(sourcesQuery("qa-old")));
    expect(e).toMatchObject({ kind: "http", status: 404, problem: { code: "environment-not-found" } });
  });

  it("rejects a network failure as an unreachable ApiError", async () => {
    server.use(http.get("*/api/v1/environments/:environment/sources", () => HttpResponse.error()));
    const e = await rejection(createQueryClient().fetchQuery({ ...sourcesQuery("kinds"), retry: false }));
    expect(e).toEqual({ kind: "unreachable" });
  });

  it("aborts the request when the query is cancelled", async () => {
    let signal: AbortSignal | null | undefined;
    const spy = vi.spyOn(globalThis, "fetch").mockImplementation((input, init) => {
      signal = init?.signal ?? (input instanceof Request ? input.signal : undefined);
      return new Promise<Response>((_resolve, reject) => {
        signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")));
      });
    });
    const client = createQueryClient();
    try {
      const pending = client.fetchQuery({ ...sourcesQuery("kinds"), retry: false }).catch(() => undefined);
      await vi.waitFor(() => expect(spy).toHaveBeenCalledTimes(1));
      expect(signal?.aborted).toBe(false);
      await client.cancelQueries({ queryKey: sourcesKey("kinds") });
      expect(signal?.aborted).toBe(true);
      await pending;
    } finally {
      spy.mockRestore();
      client.clear();
    }
  });
});
