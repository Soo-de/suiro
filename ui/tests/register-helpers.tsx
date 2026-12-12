import { act, cleanup, fireEvent, screen, within } from "@testing-library/react";
import type { UserEvent } from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, beforeEach, expect, vi } from "vitest";
import { Api, fixture, nav, setVisibility, until, type Doc, type ReplyFn } from "./environments-helpers";

export class FakeRegApi extends Api {
  sources = new Map<string, ReplyFn>();
  /** Every request that is not a GET. The panel must send none. */
  writes: string[] = [];
  override reset(): void {
    super.reset();
    this.sources = new Map();
    this.writes = [];
  }
  setSources(env: string, name: string, status = 200): void {
    this.sources.set(env, {
      status,
      body: fixture(name),
      type: status === 200 ? "application/json" : "application/problem+json",
    });
  }
  sourceCalls(): number {
    return this.log.filter((u) => u.endsWith("/sources")).length;
  }
}

async function fakeRegRespond(r: ReplyFn): Promise<Response> {
  const v = typeof r === "function" ? await r() : r;
  if (v === "network") return HttpResponse.error();
  const body = typeof v.body === "string" ? v.body : JSON.stringify(v.body ?? {});
  return new HttpResponse(body, { status: v.status ?? 200, headers: { "content-type": v.type ?? "application/json" } });
}

export function testRegSetup(): FakeRegApi {
  const api = new FakeRegApi();
  const get = (request: Request) => api.log.push(new URL(request.url).pathname);
  const server = setupServer(
    http.get("*/api/v1/reasons", () => fakeRegRespond({ body: fixture("reasons") })),
    http.get("*/api/v1/environments", ({ request }) => {
      get(request);
      return fakeRegRespond(api.list);
    }),
    http.get("*/api/v1/environments/:environment/sources", ({ request, params }) => {
      get(request);
      const r = api.sources.get(String(params["environment"]));
      return fakeRegRespond(r ?? { status: 404, body: fixture("sources-not-found"), type: "application/problem+json" });
    }),
    http.get("*/api/v1/analyses/:id", ({ request, params }) => {
      get(request);
      return fakeRegRespond(api.analyses.get(Number(params["id"])) ?? "network");
    }),
  );
  server.events.on("request:start", ({ request }) => {
    if (request.method !== "GET") api.writes.push(request.method + " " + request.url);
  });
  vi.setConfig({ testTimeout: 15_000 });
  const clipboard = Object.getOwnPropertyDescriptor(navigator, "clipboard");
  beforeAll(() => server.listen());
  beforeEach(() => {
    localStorage.clear();
    sessionStorage.clear();
    api.reset();
  });
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    setVisibility("visible");
    server.resetHandlers();
    if (clipboard) Object.defineProperty(navigator, "clipboard", clipboard);
    else Reflect.deleteProperty(navigator, "clipboard");
    expect(api.writes).toEqual([]);
  });
  afterAll(() => server.close());
  return api;
}

/** The recorded environment list with its first entry renamed to `lab`. */
export function testRegLabList(): Doc {
  const list = fixture("environments");
  list.items[0].name = "lab";
  return list;
}

/** Values following the recorded data/store source in the existing environment cluster-namespaces. */
export const testRegStore = {
  environmentMode: "existing",
  newEnvironment: "",
  existingEnvironment: "cluster-namespaces",
  team: "data",
  name: "store",
  repoURL: "https://github.com/example/store",
  path: ".",
  targetRevision: "main",
  render: "plain",
  valueFiles: "",
  namespace: "data",
};

/** The values of golden case G1. */
export const testRegNew = {
  environmentMode: "new",
  newEnvironment: "payments-dev",
  existingEnvironment: "",
  team: "payments",
  name: "api",
  repoURL: "https://github.com/acme/payments",
  path: "deploy/chart",
  targetRevision: "main",
  render: "helm",
  valueFiles: "values-dev.yaml",
  namespace: "payments",
};

export const TEST_REG_STATE_KEY = "suiro.registerPanel";
export function testRegSeed(values: object, extra: object = {}): void {
  sessionStorage.setItem(TEST_REG_STATE_KEY, JSON.stringify({ values, ...extra }));
}

export const testRegDialog = (): HTMLElement => screen.getByRole("dialog", { name: "Register an application" });
export const testRegQueryDialog = (): HTMLElement | null => screen.queryByRole("dialog", { name: "Register an application" });
export const testRegOpen = (): Promise<HTMLElement> => until(testRegDialog);
export const testRegIn = () => within(testRegDialog());
export const testRegText = (): string => (testRegDialog().textContent ?? "").replace(/\s+/g, " ");
export const testRegHas = (text: string): Promise<void> => until(() => expect(testRegText()).toContain(text));

const labelled = (label: string) => new RegExp("^" + label + "(\\s*\\(?optional\\)?)?\\s*\\*?$", "i");
export const testRegBox = (label: string): HTMLInputElement =>
  testRegIn().getByRole<HTMLInputElement>("textbox", { name: labelled(label) });
export const testRegQueryBox = (label: string) => testRegIn().queryByRole("textbox", { name: labelled(label) });
export const testRegSelect = (): HTMLSelectElement =>
  testRegIn().getByRole<HTMLSelectElement>("combobox", { name: labelled("Environment") });
export const testRegRadio = (name: string): HTMLElement => testRegIn().getByRole("radio", { name });
export const testRegSelected = (): string => testRegSelect().selectedOptions[0]?.textContent?.trim() ?? "";

/** A button or link of the dialog (or of the page) by its exact name. */
export function testRegControl(name: string, root: HTMLElement = testRegDialog()): HTMLElement {
  const el = testRegQueryControl(name, root);
  if (!el) throw new Error("no control " + name);
  return el;
}
export function testRegQueryControl(name: string, root: HTMLElement = testRegDialog()): HTMLElement | null {
  return within(root).queryByRole("button", { name }) ?? within(root).queryByRole("link", { name });
}
export const testRegDisabled = (el: HTMLElement): boolean =>
  (el as HTMLButtonElement).disabled || el.getAttribute("aria-disabled") === "true";
export const testRegPress = (name: string): void => void fireEvent.click(testRegControl(name));

/** A role=status element of the dialog holding `text`. */
export function testRegNote(text: string): HTMLElement {
  const hit = testRegIn()
    .queryAllByRole("status")
    .find((el) => (el.textContent ?? "").replace(/\s+/g, " ").includes(text));
  if (!hit) throw new Error("no status note: " + text);
  return hit;
}
export const testRegQueryNote = (text: string): HTMLElement | null => {
  try {
    return testRegNote(text);
  } catch {
    return null;
  }
};

export const testRegSteps = (): HTMLElement => testRegIn().getByRole("list", { name: "Registration steps" });
export function testRegCurrentStep(): string {
  return testRegSteps().querySelector('[aria-current="step"]')?.textContent ?? "";
}
export const testRegProgress = (): HTMLElement => screen.getByRole("list", { name: "Progress" });
export const testRegProgressText = (): string => (testRegProgress().textContent ?? "").replace(/\s+/g, " ");

export async function testRegFill(u: UserEvent, label: string, value: string): Promise<void> {
  const box = testRegBox(label);
  await u.clear(box);
  if (value) await u.type(box, value.replace(/[{[]/g, "$&$&"));
}

/** Fills every required field of a new-environment form. */
export async function testRegFillAll(u: UserEvent, environment = "payments-dev"): Promise<void> {
  await testRegFill(u, "Environment name", environment);
  await testRegFill(u, "Team", "payments");
  await testRegFill(u, "Name", "api");
  await testRegFill(u, "Repository URL", "https://github.com/acme/payments");
  await testRegFill(u, "Branch or tag", "main");
  await testRegFill(u, "Namespace", "payments");
}

export async function testRegBack(delta = -1): Promise<void> {
  await act(async () => {
    nav.go(delta);
    await Promise.resolve();
  });
}
