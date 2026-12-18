import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { vi } from "vitest";
import { fixture, until, where, type Doc } from "./environments-helpers";
import { fakePathsOn, fakePathsReply, testPathsUrl } from "./paths-helpers";

export const testMapPage = "/e/cluster-namespaces/paths";
export const testMapAddress = (more = "") => `${testMapPage}?view=map${more}`;
export const testMapLabel = /\d+ box(es)?, \d+ arrows? drawn; the list view has the same paths\.$/;

/** React Flow's wrappers carry pointer-events styles that say nothing about a real browser here. */
export const testMapUser = () => userEvent.setup({ pointerEventsCheck: 0 });

export const testMapSection = (): HTMLElement => screen.getByRole("region", { name: testMapLabel });
export const testMapQuerySection = (): HTMLElement | null => screen.queryByRole("region", { name: testMapLabel });

/** Waits for the canvas: a section with its label and at least one node link. */
export async function testMapDrawn(label: RegExp | string = testMapLabel): Promise<HTMLElement> {
  return until(() => {
    const s = screen.getByRole("region", { name: label });
    if (testMapNodeLinks(s).length === 0) throw new Error("no nodes yet: " + (s.textContent ?? ""));
    return s;
  });
}

const params = (a: Element) => testPathsUrl(a.getAttribute("href") ?? "").searchParams;
const BOX_KEYS = ["namespace", "endpoint"];

/** The links of the boxes and nodes: links inside the canvas that open one namespace or endpoint. */
export const testMapNodeLinks = (root: ParentNode = document): HTMLElement[] =>
  [...root.querySelectorAll<HTMLElement>(".react-flow a[href]")].filter(
    (a) => !a.hasAttribute("aria-label") && BOX_KEYS.some((k) => params(a).has(k)),
  );

/** The node link that opens `value` ("data" for a namespace, "internet" or a key for an endpoint). */
export function testMapNodeLink(key: "namespace" | "endpoint", value: string): HTMLElement {
  const found = testMapNodeLinks(testMapSection()).find((a) => params(a).get(key) === value);
  if (!found) throw new Error(`no node link ${key}=${value}`);
  return found;
}

export const testMapArrows = (): Element[] => [...testMapSection().querySelectorAll("a[aria-label*=' to ']")];
export const testMapArrowNames = (): string[] => testMapArrows().map((a) => a.getAttribute("aria-label")!).sort();
export const testMapArrow = (name: string | RegExp): HTMLElement => within(testMapSection()).getByRole("link", { name });
export const testMapQueryArrow = (name: string | RegExp): HTMLElement | null =>
  within(testMapSection()).queryByRole("link", { name });

/**
 * Everything that could fade an element: the classes, styles, opacity and data attributes of it, its contents and
 * its SVG ancestors. Equal marks mean it looks the same.
 */
export function testMapMark(el: Element): string {
  const own = (e: Element) =>
    [...e.attributes]
      .filter((a) => a.name === "class" || a.name === "style" || a.name.includes("opacity") || a.name.startsWith("data-"))
      .map((a) => `${a.name}=${a.value}`)
      .join(";");
  const chain: Element[] = [el, ...el.querySelectorAll("*")];
  for (let p = el.parentElement; p && p instanceof SVGElement; p = p.parentElement) chain.push(p);
  return chain.map(own).join("|");
}

export const testMapParams = (key: string): string[] => testPathsUrl(where()).searchParams.getAll(key);

/** Answers analysis `id` with its recording after `change`. */
export function testMapSummaryDouble(change: (s: Doc) => void, id = 1) {
  const body = fixture(`analysis-${id}`);
  change(body);
  return fakePathsOn(`/api/v1/analyses/${id}`, () => fakePathsReply(body));
}

export function testMapNarrow(narrow: boolean): void {
  vi.stubGlobal("matchMedia", (query: string) => ({
    media: query,
    matches: narrow && query.replace(/\s/g, "") === "(width<600px)",
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => true,
  }));
}
