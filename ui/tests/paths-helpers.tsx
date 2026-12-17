import { cleanup, render, screen, within } from "@testing-library/react";
import { HttpResponse, http } from "msw";
import { setupServer } from "msw/node";
import type { QueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { MemoryRouter, useLocation, useNavigate } from "react-router";
import { afterAll, afterEach, beforeAll, beforeEach, vi } from "vitest";
import { AppProviders } from "../src/app/providers";
import { AppRoutes } from "../src/app/routes";
import { rememberListOrder } from "../src/lib/list-order";
import { scenarios } from "../src/mocks/handlers";
import { fixture, nav, queryCellText, renderPage, setVisibility, testQueryClient, until, type Doc } from "./environments-helpers";
import { testOverviewSquash } from "./overview-helpers";

/** The mocked server of the Paths tests: a mock scenario, plus doubles layered on top. */
export function testPathsSetup() {
  const server = setupServer();
  const log: string[] = [];
  server.events.on("request:start", ({ request }) => {
    const u = new URL(request.url);
    log.push(u.pathname + u.search);
  });
  vi.setConfig({ testTimeout: 30_000 });
  beforeAll(() => server.listen());
  beforeEach(() => {
    localStorage.clear();
    rememberListOrder([]);
    log.length = 0;
    server.resetHandlers(...scenarios["default"]!);
  });
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.useRealTimers();
    setVisibility("visible");
  });
  afterAll(() => server.close());
  const of = (pattern: RegExp) => log.filter((l) => pattern.test(l.split("?")[0]!));
  return {
    server,
    log,
    use: (name: string) => server.resetHandlers(...scenarios[name]!),
    /** A scenario whose swap clock starts at its first request in this test. */
    async fresh(name: string) {
      vi.resetModules();
      const m = await import("../src/mocks/handlers");
      server.resetHandlers(...m.scenarios[name]!);
    },
    summaries: () => of(/^\/api\/v1\/analyses\/\d+$/),
    lists: () => of(/\/paths$/),
    details: () => of(/\/paths\/detail$/),
    sources: () => of(/\/sources$/),
    reasons: () => of(/\/reasons$/),
  };
}

export const fakePathsReply = (body: unknown, status = 200): Response =>
  new HttpResponse(JSON.stringify(body), {
    status,
    headers: { "content-type": status === 200 ? "application/json" : "application/problem+json" },
  });
export const fakePathsProblem = (status: number, code: string, detail = "double"): Response =>
  fakePathsReply({ type: "about:blank", title: "x", status, code, detail }, status);
/** A double of one GET endpoint; `respond` gets the request URL. */
export const fakePathsOn = (path: string, respond: (u: URL) => Response | Promise<Response>) =>
  http.get("*" + path, ({ request }) => respond(new URL(request.url)));

/** A promise and the function that resolves it, for replies a test releases itself. */
export function fakePathsGate(): { wait: Promise<void>; open: () => void } {
  let open!: () => void;
  const wait = new Promise<void>((res) => (open = res));
  return { wait, open: () => open() };
}

export const testPathsDb = "k8s:apps/Deployment/data/db";
export const testPathsReader = "k8s:apps/Deployment/analytics/reader";
export const testPathsMailer = "k8s:apps/Deployment/marketing/mailer";
export const testPathsScratch = "k8s:apps/Deployment/sandbox/scratch";
export const testPathsNS4 = "namespace=analytics&namespace=data&namespace=marketing&namespace=sandbox";
export const testPathsList = "/e/cluster-namespaces/paths";
export const testPathsAll = (): Doc[] => fixture("paths-1-page").items;

export const testPathsOpen = (path = testPathsList) => renderPage({ path });

/** Renders like renderPage, but hands out the query client so that a test can force a refetch. */
export function testPathsOpenWithClient(path = testPathsList): QueryClient {
  const client = testQueryClient();
  function Probe() {
    const loc = useLocation();
    const n = useNavigate();
    useEffect(() => {
      nav.go = (d) => void n(d);
    }, [n]);
    return <div data-testid="where">{loc.pathname + loc.search}</div>;
  }
  render(
    <AppProviders queryClient={client}>
      <MemoryRouter initialEntries={[path]}>
        <AppRoutes />
        <Probe />
      </MemoryRouter>
    </AppProviders>,
  );
  return client;
}

export const testPathsUrl = (at: string): URL => new URL(at, "http://x");
/** The query of an address or request as sorted "key=value" pairs, decoded. */
export const testPathsQuery = (at: string): string =>
  [...testPathsUrl(at).searchParams].map(([k, v]) => `${k}=${v}`).sort().join("&");

export const testPathsTable = (): HTMLElement => screen.getByRole("table", { name: "Paths" });
export const testPathsQueryTable = (): HTMLElement | null => screen.queryByRole("table", { name: "Paths" });
/** The data rows: every row without a column header. */
export const testPathsRows = (): HTMLElement[] =>
  within(testPathsTable())
    .getAllByRole("row")
    .filter((r) => within(r).queryAllByRole("columnheader").length === 0);
export const testPathsCells = (r: HTMLElement): HTMLElement[] => within(r).getAllByRole("cell");
export const testPathsCellText = (r: HTMLElement, i: number): string =>
  testOverviewSquash(testPathsCells(r)[i]?.textContent ?? "");
export const testPathsKeyOf = (cell: HTMLElement): string =>
  cell.querySelector("[title]")?.getAttribute("title") ?? "";

/** Waits until the table has `n` rows (at least one when `n` is omitted). */
export async function testPathsLoaded(n?: number): Promise<HTMLElement[]> {
  return until(() => {
    const rows = testPathsRows();
    if (n === undefined ? rows.length === 0 : rows.length !== n) throw new Error(`${rows.length} rows`);
    if (testPathsBusy()) throw new Error("still busy");
    return rows;
  });
}

/** The element whose whole text is `text`, ignoring whitespace, or null. */
export const testPathsLine = (text: string): HTMLElement | null => queryCellText(document.body, text);
export function testPathsSee(text: string): HTMLElement {
  const el = testPathsLine(text);
  if (!el) throw new Error(`no element reads "${text}" in: ${testOverviewSquash(document.body.textContent ?? "")}`);
  return el;
}

/** A skeleton, however it is marked: the contract names no DOM for it. */
export const testPathsBusy = (): Element | null => document.querySelector('[aria-busy="true"], [class*="skel"]');
export const testPathsButton = (name: string | RegExp): HTMLElement => screen.getByRole("button", { name });
export const testPathsQueryButton = (name: string | RegExp): HTMLElement | null => screen.queryByRole("button", { name });

/** A row link's data-path text, also the form the contract gives for focus return. */
export const testPathsRef = (source: string, destination: string, ports = "tcp/0-65535"): string =>
  `${source} → ${destination} : ${ports}`;
export const testPathsRowLink = (ref: string): HTMLElement => {
  const a = document.querySelector<HTMLElement>(`a[data-path="${ref}"]`);
  if (!a) throw new Error("no row link " + ref);
  return a;
};
/** The list address with a path open. */
export function testPathsAt(
  source: string,
  destination: string,
  ports = "tcp/0-65535",
  env = "cluster-namespaces",
  more = "",
): string {
  const q = new URLSearchParams({ "path.source": source, "path.destination": destination, "path.ports": ports });
  return `/e/${env}/paths?${q.toString()}${more}`;
}
export const testPathsPanel = (): HTMLElement => screen.getByRole("complementary", { name: "Path details" });
export const testPathsQueryPanel = (): HTMLElement | null =>
  screen.queryByRole("complementary", { name: "Path details" });
export const testPathsPanelHeading = (name: string): HTMLElement =>
  within(testPathsPanel()).getByRole("heading", { level: 2, name });

/** A button or link by name: the contract names these actions, not their element. */
export const testPathsAction = (name: string | RegExp): HTMLElement | null =>
  screen.queryByRole("button", { name }) ?? screen.queryByRole("link", { name });

/** Answers analysis 1's path list by filtering its recorded rows, for queries no fixture recorded. */
export const fakePathsFiltering = () =>
  fakePathsOn("/api/v1/analyses/1/paths", (u) => {
    const q = u.searchParams;
    const ns = (key: string): string => (key.startsWith("k8s:") ? (key.split("/")[2] ?? "") : "");
    const inList = (name: string, key: string) => q.getAll(name).length === 0 || q.getAll(name).includes(ns(key));
    const items = testPathsAll().filter((p) => {
      const { source: s, destination: d } = p.key;
      const either = q.getAll("namespace");
      return (
        (either.length === 0 || either.includes(ns(s)) || either.includes(ns(d))) &&
        inList("sourceNamespace", s) &&
        inList("destinationNamespace", d) &&
        (!q.get("source") || q.get("source") === s) &&
        (!q.get("destination") || q.get("destination") === d) &&
        (!q.get("endpoint") || q.get("endpoint") === s || q.get("endpoint") === d) &&
        (q.getAll("verdict").length === 0 || q.getAll("verdict").includes(p.verdict))
      );
    });
    return fakePathsReply({ items });
  });
