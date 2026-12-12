import { act, cleanup, fireEvent, screen } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, beforeEach, vi } from "vitest";
import { fixture, setVisibility, type Doc, type Reply, type ReplyFn } from "./environments-helpers";

async function testOverviewRespond(r: ReplyFn): Promise<Response> {
  const v = typeof r === "function" ? await r() : r;
  if (v === "network") return HttpResponse.error();
  const status = v.status ?? 200;
  const body = typeof v.body === "string" ? v.body : JSON.stringify(v.body ?? {});
  const type = v.type ?? (typeof v.body === "string" ? "text/plain" : "application/json");
  return new HttpResponse(body, { status, headers: { "content-type": type } });
}

export const testOverviewProblem = (name: string, status: number): Reply => ({
  status,
  type: "application/problem+json",
  body: fixture(name),
});

/** The mocked server. An analysis id or environment without a reply is a network error. */
export class TestOverviewApi {
  list: ReplyFn = "network";
  analyses = new Map<number, ReplyFn>();
  sources = new Map<string, ReplyFn>();
  /** The reason table; its requests are not logged. */
  reasons: ReplyFn = "network";
  log: string[] = [];

  reset(): void {
    this.list = { body: fixture("environments") };
    this.reasons = { body: fixture("reasons") };
    this.analyses = new Map<number, ReplyFn>([
      [1, { body: fixture("analysis-1") }],
      [2, { body: fixture("analysis-2") }],
      [3, { body: fixture("analysis-3") }],
      [25, { body: fixture("analysis-25-failed") }],
    ]);
    this.sources = new Map<string, ReplyFn>([
      ["cluster-namespaces", { body: fixture("sources-cluster-namespaces-connected") }],
      ["expectations", { body: fixture("sources-expectations") }],
      ["kinds", { body: fixture("sources-kinds") }],
    ]);
    this.log = [];
  }
  setList(body: unknown): void {
    this.list = { body };
  }
  /** Replaces the list with a recorded one. */
  useList(name: string): Doc {
    const body = fixture(name);
    this.setList(body);
    return body;
  }
  setAnalysis(id: number, body: Doc): void {
    this.analyses.set(id, { body });
  }
  setSources(env: string, body: Doc): void {
    this.sources.set(env, { body });
  }
  listCalls(): number {
    return this.log.filter((u) => u === "/api/v1/environments").length;
  }
  analysisCalls(id?: number): number {
    return this.log.filter((u) => (id === undefined ? u.startsWith("/api/v1/analyses/") : u === "/api/v1/analyses/" + id)).length;
  }
  sourcesCalls(): number {
    return this.log.filter((u) => u.endsWith("/sources")).length;
  }
}

export function testOverviewSetup(): TestOverviewApi {
  const api = new TestOverviewApi();
  const record = (request: Request) => api.log.push(new URL(request.url).pathname);
  const server = setupServer(
    http.get("*/api/v1/reasons", () => testOverviewRespond(api.reasons)),
    http.get("*/api/v1/environments", ({ request }) => {
      record(request);
      return testOverviewRespond(api.list);
    }),
    http.get("*/api/v1/environments/:env/sources", ({ request, params }) => {
      record(request);
      return testOverviewRespond(api.sources.get(String(params["env"])) ?? "network");
    }),
    http.get("*/api/v1/analyses/:id", ({ request, params }) => {
      record(request);
      return testOverviewRespond(api.analyses.get(Number(params["id"])) ?? "network");
    }),
  );
  vi.setConfig({ testTimeout: 20_000 });
  beforeAll(() => server.listen());
  beforeEach(() => {
    localStorage.clear();
    api.reset();
  });
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.useRealTimers();
    setVisibility("visible");
    server.resetHandlers();
  });
  afterAll(() => server.close());
  return api;
}

/** Text without any whitespace, so assertions do not depend on how the text is split into elements. */
export const testOverviewSquash = (s: string): string => s.replace(/\s+/g, "");
export const testOverviewPage = (): string => testOverviewSquash(document.body.textContent ?? "");

/** Throws unless the page (or `within`) contains `text`, ignoring whitespace. */
export function testOverviewHas(text: string, within: string = testOverviewPage()): void {
  if (!within.includes(testOverviewSquash(text))) throw new Error(`no "${text}" in: ${within}`);
}
export const testOverviewLacks = (text: string, within: string = testOverviewPage()): boolean =>
  !within.includes(testOverviewSquash(text));

export const testOverviewH1 = (name: string): HTMLElement => screen.getByRole("heading", { level: 1, name });
export const testOverviewH2 = (name: string): HTMLElement => screen.getByRole("heading", { level: 2, name });
export const testOverviewQueryH2 = (name: string): HTMLElement | null => screen.queryByRole("heading", { level: 2, name });

/** The squashed text that follows the h2 `name`, up to the next h2. */
export function testOverviewSection(name: string): string {
  const start = testOverviewH2(name);
  const next = screen.getAllByRole("heading", { level: 2 }).find(
    (h) => h !== start && start.compareDocumentPosition(h) & Node.DOCUMENT_POSITION_FOLLOWING,
  );
  const range = document.createRange();
  range.setStartAfter(start);
  if (next) range.setEndBefore(next);
  else range.setEnd(document.body, document.body.childNodes.length);
  return testOverviewSquash(range.toString());
}

/** A click that works under fake timers, where userEvent would hang. */
export async function testOverviewClick(el: Element): Promise<void> {
  await act(async () => {
    fireEvent.click(el);
  });
}

export const testOverviewButton = (name: string): HTMLElement => screen.getByRole("button", { name });
export const testOverviewQueryButton = (name: string): HTMLElement | null => screen.queryByRole("button", { name });
