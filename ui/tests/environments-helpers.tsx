/* eslint-disable react-refresh/only-export-components */
import { act, cleanup, render, screen, within } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import { setupServer } from "msw/node";
import type { QueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { MemoryRouter, useLocation, useNavigate } from "react-router";
import { afterAll, afterEach, beforeAll, beforeEach, vi } from "vitest";
import { createQueryClient } from "../src/api/query";
import { AppProviders } from "../src/app/providers";
import type { Permissions } from "../src/app/permissions";
import { AppRoutes } from "../src/app/routes";

// eslint-disable-next-line @typescript-eslint/no-explicit-any
export type Doc = any;

const fixtureFiles = import.meta.glob<{ body: unknown }>(["../src/mocks/fixtures/*.json", "!../src/mocks/fixtures/index.json"], {
  eager: true,
  import: "default",
});

/** A deep copy of a recorded fixture body, ready to be edited by a test. */
export function fixture(name: string): Doc {
  const f = fixtureFiles["../src/mocks/fixtures/" + name + ".json"];
  if (!f) throw new Error("no fixture " + name);
  return structuredClone(f.body);
}

export type Reply = { status?: number; body?: unknown; type?: string } | "network";
export type ReplyFn = Reply | (() => Reply | Promise<Reply>);

export const problem500: Reply = { status: 500, type: "application/problem+json", body: fixture("environments-error") };
export const notFound404: Reply = {
  status: 404,
  type: "application/problem+json",
  body: { type: "about:blank", title: "Not Found", status: 404, detail: "no such analysis", code: "analysis-not-found" },
};
export const text = (status: number, body = "boom"): Reply => ({ status, body, type: "text/plain" });

/** A reply that waits until `release` is called. */
export function hold(): { reply: () => Promise<Reply>; release: (r?: Reply) => void } {
  let release!: (r: Reply) => void;
  const p = new Promise<Reply>((res) => (release = res));
  return { reply: () => p, release: (r) => release(r ?? {}) };
}

// The requests of an Api test that are not fully answered yet. A held one waits on the test, not on the server.
const open = new Map<string, { held: boolean }>();
const REQUEST_ID = "x-test-request";
let requests = 0;

/** Wraps `fetch` so that a request stays in `open` until its whole body has arrived. */
function tracked(fetch: typeof globalThis.fetch): typeof globalThis.fetch {
  return async (input, init) => {
    const id = String(++requests);
    const headers = new Headers(init?.headers);
    headers.set(REQUEST_ID, id);
    open.set(id, { held: false });
    try {
      const res = await fetch(input, { ...init, headers });
      return new Response(await res.arrayBuffer(), res);
    } finally {
      open.delete(id);
    }
  };
}

/**
 * Lets the event loop run until every request that is not held has its answer. Fake time says nothing about how
 * long that takes, so it must not advance past a request that is still on its way.
 */
async function settle(): Promise<void> {
  while ([...open.values()].some((r) => !r.held)) {
    await act(() => new Promise<void>((r) => setImmediate(r)));
  }
}

async function respond(r: ReplyFn, request: Request): Promise<Response> {
  const reply = typeof r === "function" ? r() : r;
  const entry = open.get(request.headers.get(REQUEST_ID) ?? "");
  if (entry) entry.held = reply instanceof Promise;
  const v = await reply;
  if (entry) entry.held = false;
  if (v === "network") return HttpResponse.error();
  const status = v.status ?? 200;
  if (typeof v.body === "string") {
    return new HttpResponse(v.body, { status, headers: { "content-type": v.type ?? "text/plain" } });
  }
  return new HttpResponse(JSON.stringify(v.body ?? {}), {
    status,
    headers: { "content-type": v.type ?? "application/json" },
  });
}

/** The mocked server: list reply, per-id analysis replies (an unknown id is a network error) and a request log. */
export class Api {
  list: ReplyFn = { body: fixture("environments") };
  analyses = new Map<number, ReplyFn>();
  log: string[] = [];

  constructor() {
    this.reset();
  }
  reset(): void {
    this.list = { body: fixture("environments") };
    this.analyses = new Map<number, ReplyFn>([
      [1, { body: fixture("analysis-1") }],
      [2, { body: fixture("analysis-2") }],
      [3, { body: fixture("analysis-3") }],
    ]);
    this.log = [];
  }
  setList(body: unknown): void {
    this.list = { body };
  }
  setAnalysis(id: number, body: Doc): void {
    this.analyses.set(id, { body });
  }
  setAnalysisReply(id: number, r: ReplyFn): void {
    this.analyses.set(id, r);
  }
  listCalls(): number {
    return this.log.filter((u) => u === "/api/v1/environments").length;
  }
  analysisCalls(id?: number): number {
    return this.log.filter((u) => (id === undefined ? u.startsWith("/api/v1/analyses/") : u === "/api/v1/analyses/" + id)).length;
  }
}

/** Starts msw for the file and returns the Api, reset before every test. */
export function setupApi(): Api {
  const api = new Api();
  const server = setupServer(
    http.get("*/api/v1/environments", ({ request }) => {
      api.log.push(new URL(request.url).pathname);
      return respond(api.list, request);
    }),
    http.get("*/api/v1/analyses/:id", ({ request, params }) => {
      api.log.push(new URL(request.url).pathname);
      const r = api.analyses.get(Number(params["id"]));
      return respond(r ?? "network", request);
    }),
  );
  // Real-time waits get headroom on a loaded machine (see `until`).
  vi.setConfig({ testTimeout: 15_000 });
  beforeAll(() => {
    server.listen();
    globalThis.fetch = tracked(globalThis.fetch);
  });
  beforeEach(() => {
    localStorage.clear();
    api.reset();
    open.clear();
  });
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    setVisibility("visible");
    server.resetHandlers();
  });
  afterAll(() => server.close());
  return api;
}

export const nav = { go: (delta: number): void => void delta };

function Probe() {
  const loc = useLocation();
  const n = useNavigate();
  useEffect(() => {
    nav.go = (d) => void n(d);
  }, [n]);
  return <div data-testid="where">{loc.pathname + loc.search}</div>;
}

/**
 * A query client with the app's retry policy. Unless `clientRetryDelay` is set, retries fire without delay, so
 * tests that are not about retry timing do not wait seconds of real time for them.
 */
export function testQueryClient(clientRetryDelay = false): QueryClient {
  const client = createQueryClient();
  if (!clientRetryDelay) {
    const defaults = client.getDefaultOptions();
    client.setDefaultOptions({ ...defaults, queries: { ...defaults.queries, retryDelay: 0 } });
  }
  return client;
}

export function renderPage(
  opts: { path?: string; entries?: string[]; permissions?: Permissions; clientRetryDelay?: boolean } = {},
) {
  const entries = opts.entries ?? [opts.path ?? "/environments"];
  return render(
    <AppProviders queryClient={testQueryClient(opts.clientRetryDelay)} {...(opts.permissions ? { permissions: opts.permissions } : {})}>
      <MemoryRouter initialEntries={entries} initialIndex={entries.length - 1}>
        <AppRoutes />
        <Probe />
      </MemoryRouter>
    </AppProviders>,
  );
}

export const where = (): string => screen.getByTestId("where").textContent ?? "";

export function setVisibility(state: "visible" | "hidden"): void {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => state });
  document.dispatchEvent(new Event("visibilitychange"));
}

/** Installs fake timers (clock at 12:00 local on 2026-12-09) that leave promises and I/O alone. */
export function fakeClock(now = new Date(2026, 11, 9, 12, 0, 0)): void {
  vi.useFakeTimers({ now, toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
}

/** Moves fake time forward by `ms`, settling requests after every timer on the way, and returns settled. */
export async function advance(ms: number): Promise<void> {
  // A timer of our own marks the end of the window, so that stepping timer by timer cannot overshoot it.
  let reached = false;
  setTimeout(() => (reached = true), ms);
  while (!reached) {
    await settle();
    await act(async () => {
      await vi.advanceTimersToNextTimerAsync();
    });
  }
  // What is due now can still put an answer on the screen (a zero-delay timer) or start another request.
  let seen: number;
  do {
    await settle();
    seen = requests;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
  } while (requests !== seen);
}

/** Retries `fn` until it stops throwing, advancing fake time or waiting real time between tries. */
export async function until<T>(fn: () => T, maxMs = 10_000): Promise<T> {
  const fake = vi.isFakeTimers();
  const step = fake ? 100 : 20;
  let waited = 0;
  for (;;) {
    if (fake) await settle();
    try {
      return fn();
    } catch (e) {
      if (waited >= maxMs) throw e;
    }
    await act(async () => {
      if (fake) await vi.advanceTimersByTimeAsync(step);
      else await new Promise((r) => setTimeout(r, step));
    });
    waited += step;
  }
}

export const listEl = (): HTMLElement => screen.getByRole("list", { name: "Environments" });
export const rows = (): HTMLElement[] => within(listEl()).getAllByRole("listitem");

/** The name shown in a row: the first titled element that is not the time. */
export function rowName(li: HTMLElement): string {
  return li.querySelector("[title]:not(time)")?.getAttribute("title") ?? "";
}
export const rowNames = (): string[] => rows().map(rowName);
export const row = (name: string): HTMLElement => {
  const li = rows().find((r) => rowName(r) === name);
  if (!li) throw new Error("no row " + name + " in " + rowNames().join(","));
  return li;
};
export const flat = (el: HTMLElement): string => (el.textContent ?? "").replace(/\s+/g, " ").trim();

/**
 * The element in `li` whose text content reads `text` ("3 findings"), where the count and the word may be
 * separate elements with or without whitespace between them. Throws when there is none.
 */
export function cellText(li: HTMLElement, text: string): HTMLElement {
  const found = queryCellText(li, text);
  if (!found) throw new Error(`no "${text}" in ${flat(li)}`);
  return found;
}
export function queryCellText(li: HTMLElement, text: string): HTMLElement | null {
  const want = text.replace(/\s+/g, "");
  const norm = (el: Element) => (el.textContent ?? "").replace(/\s+/g, "");
  const hits = Array.from(li.querySelectorAll<HTMLElement>("*")).filter((el) => norm(el) === want);
  // The innermost match is the cell content itself rather than a wrapper around it.
  return hits.find((el) => !hits.some((o) => o !== el && el.contains(o))) ?? null;
}

export const waitList = (timeout = 10_000): Promise<HTMLElement> => until(listEl, timeout);
export const stripEl = (): HTMLElement => screen.getByRole("status");

export const PENDING_KEY = "suiro.pendingRegistrations";
export function pend(...entries: { environment: string; createdAt: string; [k: string]: unknown }[]): void {
  localStorage.setItem(PENDING_KEY, JSON.stringify(entries));
}
