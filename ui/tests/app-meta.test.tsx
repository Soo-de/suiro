import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import { execSync } from "node:child_process";
import { describe, expect, it } from "vitest";
import { VersionLabel } from "../src/components/version-label";
import { renderPage, until } from "./environments-helpers";
import { testOverviewH1, testOverviewSetup } from "./overview-helpers";

testOverviewSetup();

/** The contract's display rule: shown as is, with a leading "v" only when it starts with a digit. */
const shown = (v: string): string => (/^[0-9]/.test(v) ? "v" + v : v);

function gitDescribe(): string | null {
  try {
    return execSync("git describe --tags --always --dirty", { encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] }).trim() || null;
  } catch {
    return null;
  }
}

/**
 * The labels the build may show. With SUIRO_VERSION set it is that value; otherwise the contract allows "dev"
 * (the vitest default) or the git description the build derives.
 */
function allowedLabels(): string[] {
  const env = process.env["SUIRO_VERSION"];
  if (env) return [shown(env)];
  const git = gitDescribe();
  return git ? ["dev", shown(git)] : ["dev"];
}

const labelText = (el: Element): string => (el.textContent ?? "").replace(/\s+/g, " ").trim();

/** Elements whose own text is the version label (the innermost match). */
function versionLabels(root: HTMLElement = document.body): HTMLElement[] {
  const want = allowedLabels();
  const hits = Array.from(root.querySelectorAll<HTMLElement>("*")).filter((el) => want.includes(labelText(el)));
  return hits.filter((el) => !hits.some((o) => o !== el && el.contains(o)));
}

describe("VersionLabel", () => {
  it("shows the build version with the v rule", () => {
    const { container } = render(<VersionLabel />);
    expect(allowedLabels()).toContain(labelText(container));
  });

  it("does not add a v to a version that does not start with a digit, nor double it", () => {
    const { container } = render(<VersionLabel />);
    const t = labelText(container);
    expect(t).not.toMatch(/^vv/);
    if (t.startsWith("v")) expect(t.slice(1)).toMatch(/^[0-9]/);
  });
});

/** The smallest element containing both `a` and `b`. */
function commonAncestor(a: Element, b: Element): Element {
  let n: Element | null = a;
  while (n && !n.contains(b)) n = n.parentElement;
  if (!n) throw new Error("no common ancestor");
  return n;
}

describe("placement", () => {
  it("Environments page: the theme select and version label sit together in the brand column footer", async () => {
    renderPage({ path: "/environments" });
    const list = await until(() => screen.getByRole("list", { name: "Environments" }));
    const selects = screen.getAllByRole("combobox", { name: "Theme" });
    const labels = versionLabels();
    expect(labels.length).toBeGreaterThan(0);
    // At least one footer pairs a select with a label and stays outside the environments list.
    const footers = selects.flatMap((s) => labels.map((l) => commonAncestor(s, l)));
    const footer = footers.find((f) => !f.contains(list) && !list.contains(f));
    expect(footer).toBeDefined();
    // The footer is a small group of its own, not the whole page.
    expect(footer).not.toBe(document.body);
    expect(footer!.contains(screen.getByRole("list", { name: "Environments" }))).toBe(false);
  });

  it("environment page: the version label and theme select are at the bottom of the Pages nav", async () => {
    renderPage({ path: "/e/kinds" });
    await until(() => testOverviewH1("Overview"));
    const nav = screen.getByRole("navigation", { name: "Pages" });
    const sel = within(nav).getByRole("combobox", { name: "Theme" });
    const labels = versionLabels(nav);
    expect(labels).toHaveLength(1);
    // Both follow the nav's items (the Overview link).
    const link = within(nav).getByRole("link", { name: "Overview" });
    expect(link.compareDocumentPosition(sel) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(link.compareDocumentPosition(labels[0]!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    // The nav still has only its page link.
    expect(within(nav).getAllByRole("link")).toHaveLength(1);
  });

  it("environment page: the theme select appears once, in the nav", async () => {
    renderPage({ path: "/e/kinds" });
    await until(() => testOverviewH1("Overview"));
    const nav = screen.getByRole("navigation", { name: "Pages" });
    const all = screen.getAllByRole("combobox", { name: "Theme" });
    expect(all.filter((s) => nav.contains(s))).toHaveLength(1);
  });
});
