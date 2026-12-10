import "@testing-library/jest-dom/vitest";
import { render, screen, within } from "@testing-library/react";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { describe, expect, it } from "vitest";
import { VersionLabel } from "../src/components/version-label";
import { renderPage, until } from "./environments-helpers";
import { testOverviewH1, testOverviewSetup } from "./overview-helpers";

testOverviewSetup();

const ROOT = resolve(__dirname, "../..");

/** The label the build shows: SUIRO_VERSION when set (with the v rule), else v + the VERSION file. */
function expected(): string {
  const env = process.env["SUIRO_VERSION"]?.trim();
  if (env) return /^[0-9]/.test(env) ? "v" + env : env;
  return "v" + readFileSync(join(ROOT, "VERSION"), "utf8").trim();
}

const labelText = (el: Element): string => (el.textContent ?? "").replace(/\s+/g, " ").trim();

/** Elements whose own text is the version label (the innermost match). */
function versionLabels(root: HTMLElement = document.body): HTMLElement[] {
  const want = expected();
  const hits = Array.from(root.querySelectorAll<HTMLElement>("*")).filter((el) => labelText(el) === want);
  return hits.filter((el) => !hits.some((o) => o !== el && el.contains(o)));
}

/** Prints the Makefile's VERSION as make resolves it, with extra `make` arguments. */
function makeVersion(args: string[] = [], env: NodeJS.ProcessEnv = {}): string {
  const dir = mkdtempSync(join(tmpdir(), "suiro-version-"));
  const probe = join(dir, "probe.mk");
  writeFileSync(probe, "suiro-print-version:\n\t@echo $(VERSION)\n");
  const clean: NodeJS.ProcessEnv = { ...process.env, ...env };
  if (!("VERSION" in env)) delete clean["VERSION"];
  return execFileSync("make", ["-s", "-C", ROOT, "-f", "Makefile", "-f", probe, ...args, "suiro-print-version"], {
    encoding: "utf8",
    env: clean,
    stdio: ["ignore", "pipe", "ignore"],
  }).trim();
}

describe("VERSION file", () => {
  it("holds 0.1.0 on one line", () => {
    expect(readFileSync(join(ROOT, "VERSION"), "utf8").trim()).toBe("0.1.0");
  });

  it("the Makefile defaults VERSION to v + the file", () => {
    expect(makeVersion()).toBe("v0.1.0");
  });

  it("an explicit VERSION= still wins", () => {
    expect(makeVersion(["VERSION=v9.9.9"])).toBe("v9.9.9");
  });

  it("a VERSION in the environment still wins", () => {
    expect(makeVersion([], { VERSION: "v8.8.8" })).toBe("v8.8.8");
  });
});

describe("VersionLabel", () => {
  it("shows the product version from the VERSION file (v0.1.0 unless SUIRO_VERSION overrides)", () => {
    const { container } = render(<VersionLabel />);
    expect(labelText(container)).toBe(expected());
    if (!process.env["SUIRO_VERSION"]?.trim()) expect(labelText(container)).toBe("v0.1.0");
  });

  it("carries no git hash or dirty marker", () => {
    const { container } = render(<VersionLabel />);
    const t = labelText(container);
    expect(t).not.toMatch(/^vv/);
    expect(t).not.toMatch(/-g[0-9a-f]{4,}|dirty|\b[0-9a-f]{7,40}\b/);
  });
});

/** The smallest element containing all of `els`. */
function commonAncestor(...els: Element[]): Element {
  let n: Element | null = els[0]!;
  while (n && !els.every((e) => n!.contains(e))) n = n.parentElement;
  if (!n) throw new Error("no common ancestor");
  return n;
}

describe("placement", () => {
  it("Environments page: version label, mode toggle and settings link sit together outside the list", async () => {
    renderPage({ path: "/environments" });
    const list = await until(() => screen.getByRole("list", { name: "Environments" }));
    await until(() => expect(versionLabels().length).toBeGreaterThan(0));
    const toggles = screen.getAllByRole("button", { name: "Switch to dark mode" });
    const gears = screen.getAllByRole("link", { name: "Settings" });
    const labels = versionLabels();
    // Every placement (brand column footer, slim row) carries all three; at least one group exists.
    const groups = toggles.flatMap((t) => gears.flatMap((g) => labels.map((l) => commonAncestor(t, g, l))));
    const footer = groups.find((f) => !f.contains(list) && !list.contains(f));
    expect(footer).toBeDefined();
    expect(footer).not.toBe(document.body);
    expect(screen.queryByRole("combobox", { name: "Theme" })).toBeNull();
  });

  // The three may sit outside the "Pages" landmark, which shell-bar.test.tsx limits to the Overview link.
  it("environment page: version label, mode toggle and settings link are at the bottom of the side nav, once each", async () => {
    renderPage({ path: "/e/kinds" });
    await until(() => testOverviewH1("Overview"));
    const nav = screen.getByRole("navigation", { name: "Pages" });
    const link = within(nav).getByRole("link", { name: "Overview" });
    const toggle = screen.getByRole("button", { name: "Switch to dark mode" });
    const gear = screen.getByRole("link", { name: "Settings" });
    const labels = versionLabels();
    expect(labels).toHaveLength(1);
    for (const el of [toggle, gear, labels[0]!]) {
      expect(link.compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
    // The side nav (the Pages nav plus these three) does not take in the page content.
    const side = commonAncestor(nav, toggle, gear, labels[0]!);
    expect(side.contains(screen.getByRole("heading", { level: 1 }))).toBe(false);
    expect(screen.queryByRole("combobox", { name: "Theme" })).toBeNull();
  });
});
