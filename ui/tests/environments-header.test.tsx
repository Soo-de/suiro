import "@testing-library/jest-dom/vitest";
import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { listEl, renderPage, row as envRow, until, waitList } from "./environments-helpers";
import { testOverviewSetup } from "./overview-helpers";

testOverviewSetup();

const NAME = "Register an application";

/** The smallest element containing all of `els`. */
function commonAncestor(...els: Element[]): HTMLElement {
  let n: HTMLElement | null = els[0] as HTMLElement;
  while (n && !els.every((e) => n!.contains(e))) n = n.parentElement;
  if (!n) throw new Error("no common ancestor");
  return n;
}

const FOCUSABLE = "a[href], button, input, select, textarea, [tabindex]:not([tabindex='-1'])";

async function header(): Promise<{ row: HTMLElement; title: HTMLElement; button: HTMLElement; filters: HTMLElement[] }> {
  renderPage({ path: "/environments" });
  await waitList();
  const title = screen.getByRole("heading", { level: 1, name: "Environments" });
  const button = screen.getByRole("button", { name: NAME });
  const filters = ["All", "Needs attention", "Failed", "Waiting"].map((n) => screen.getByRole("button", { name: new RegExp("^" + n) }));
  const row = commonAncestor(title, button, ...filters);
  return { row, title, button, filters };
}

describe("Environments header row", () => {
  it("holds the title, the filters and Register an application, apart from the list", async () => {
    const { row } = await header();
    expect(row.contains(listEl())).toBe(false);
    expect(row).not.toBe(document.body);
  });

  it("the register button keeps its accessible name and a title at every width", async () => {
    const { button } = await header();
    expect(button).toHaveAccessibleName(NAME);
    expect(button).toHaveAttribute("title", NAME);
  });

  it("the register button is the row's last control, after the title and the filters", async () => {
    const { row, title, button, filters } = await header();
    const controls = Array.from(row.querySelectorAll(FOCUSABLE));
    expect(controls[controls.length - 1]).toBe(button);
    for (const el of [title, ...filters]) {
      expect(el.compareDocumentPosition(button) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
  });
});

// The compact form itself is a container query, which jsdom cannot lay out; these pin what it relies on.
describe("Paths cell", () => {
  const cases: [string, number[]][] = [
    ["cluster-namespaces", [56, 6, 0, 2]],
    ["kinds", [24, 0, 0, 66]],
  ];
  const WORDS = ["allow", "deny", "placement", "unknown"];
  const barName = (n: number[]): string => "Paths: " + WORDS.map((w, i) => `${n[i]} ${w}`).join(", ");

  async function cell(name: string, label: string): Promise<{ li: HTMLElement; bar: HTMLElement }> {
    renderPage({ path: "/environments" });
    await waitList();
    const bar = await until(() => within(envRow(name)).getByRole("img", { name: label }));
    return { li: envRow(name), bar };
  }

  it.each(cases)("%s: the cell's title is the bar's accessible name", async (name, n) => {
    const label = barName(n);
    const { li, bar } = await cell(name, label);
    const titled = Array.from(li.querySelectorAll<HTMLElement>("[title]")).filter((e) => e.getAttribute("title") === label);
    expect(titled.some((e) => e === bar || e.contains(bar))).toBe(true);
  });

  // How the word is hidden in the compact form is left open; the legend's text must stay "N word".
  it.each(cases)("%s: the legend text keeps every number with its word, in order", async (name, n) => {
    const { li } = await cell(name, barName(n));
    const text = (li.textContent ?? "").replace(/\s+/g, " ");
    const at = WORDS.map((w, i) => text.search(new RegExp(`${n[i]} ?${w}`)));
    for (const i of at) expect(i).toBeGreaterThanOrEqual(0);
    expect(at).toEqual([...at].sort((a, b) => a - b));
  });
});
