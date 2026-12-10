import "@testing-library/jest-dom/vitest";
import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ThemeSelect } from "../src/components/theme-select";
import { applyTheme, DEFAULT_THEME, readTheme, THEME_KEY, THEMES } from "../src/theme/theme";
import { renderPage, until } from "./environments-helpers";
import { testOverviewSetup } from "./overview-helpers";

testOverviewSetup();

const html = document.documentElement;

const LIGHT = [
  ["washi", "Washi"],
  ["washi-cb", "Washi · color-blind"],
  ["kami", "Kami"],
  ["kami-cb", "Kami · color-blind"],
  ["kiri", "Kiri"],
  ["kiri-cb", "Kiri · color-blind"],
] as const;
const DARK = [
  ["sumi", "Sumi"],
  ["sumi-cb", "Sumi · color-blind"],
  ["gece", "Gece"],
  ["gece-cb", "Gece · color-blind"],
  ["urushi", "Urushi"],
  ["urushi-cb", "Urushi · color-blind"],
] as const;
const ALL = [...LIGHT, ...DARK];

const themeSelect = (): HTMLSelectElement => screen.getAllByRole("combobox", { name: "Theme" })[0] as HTMLSelectElement;

/** The inline scripts of index.html (no src), which run before the first paint. */
function inlineScripts(): string[] {
  const src = readFileSync(resolve(__dirname, "../index.html"), "utf8");
  const doc = new DOMParser().parseFromString(src, "text/html");
  return Array.from(doc.querySelectorAll("script:not([src])")).map((s) => s.textContent ?? "");
}

/** Runs index.html's early theme script, as a browser does on load. */
function runEarlyScript(): void {
  for (const code of inlineScripts()) new Function(code)();
}

/** Simulates a reload: a fresh <html> without data-theme, then the early script. */
function reload(): void {
  html.removeAttribute("data-theme");
  runEarlyScript();
}

function brokenStorage(): void {
  const boom = () => {
    throw new DOMException("denied", "SecurityError");
  };
  vi.spyOn(Storage.prototype, "getItem").mockImplementation(boom);
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(boom);
}

beforeEach(() => {
  html.removeAttribute("data-theme");
});

describe("theme module", () => {
  it("lists the 12 themes in order with their labels and dark flags", () => {
    expect(THEMES.map((t) => [t.id, t.label])).toEqual(ALL.map(([id, label]) => [id, label]));
    for (const t of THEMES) expect(t.dark).toBe(DARK.some(([id]) => id === t.id));
    expect(THEME_KEY).toBe("suiro.theme");
    expect(DEFAULT_THEME).toBe("washi");
  });

  it("every theme id has a block in tokens.css", () => {
    const css = readFileSync(resolve(__dirname, "../src/theme/tokens.css"), "utf8");
    for (const [id] of ALL) expect(css).toContain(`[data-theme="${id}"]`);
  });

  it("readTheme returns the stored known id", () => {
    localStorage.setItem(THEME_KEY, "gece-cb");
    expect(readTheme()).toBe("gece-cb");
  });

  it("readTheme falls back to washi for a missing or unknown value", () => {
    expect(readTheme()).toBe("washi");
    localStorage.setItem(THEME_KEY, "neon");
    expect(readTheme()).toBe("washi");
    localStorage.setItem(THEME_KEY, "");
    expect(readTheme()).toBe("washi");
  });

  it("readTheme falls back to washi when storage throws", () => {
    brokenStorage();
    expect(readTheme()).toBe("washi");
  });

  it("applyTheme sets data-theme on <html> and stores the id", () => {
    applyTheme("urushi");
    expect(html.getAttribute("data-theme")).toBe("urushi");
    expect(localStorage.getItem(THEME_KEY)).toBe("urushi");
  });

  it("applyTheme still switches the page when storage throws", () => {
    brokenStorage();
    expect(() => applyTheme("kami-cb")).not.toThrow();
    expect(html.getAttribute("data-theme")).toBe("kami-cb");
  });
});

describe("early theme script in index.html", () => {
  it("exists", () => {
    expect(inlineScripts().some((s) => s.includes("suiro.theme"))).toBe(true);
  });

  it("applies the stored theme before the app runs", () => {
    localStorage.setItem(THEME_KEY, "sumi");
    reload();
    expect(html.getAttribute("data-theme")).toBe("sumi");
  });

  it("falls back to washi for a missing value", () => {
    reload();
    expect(html.getAttribute("data-theme")).toBe("washi");
  });

  it("falls back to washi for an unknown value", () => {
    localStorage.setItem(THEME_KEY, "neon");
    reload();
    expect(html.getAttribute("data-theme")).toBe("washi");
  });

  it("falls back to washi when storage throws, without throwing", () => {
    brokenStorage();
    html.removeAttribute("data-theme");
    expect(() => runEarlyScript()).not.toThrow();
    expect(html.getAttribute("data-theme")).toBe("washi");
  });

  it("sets only data-theme", () => {
    localStorage.setItem(THEME_KEY, "kiri");
    const before = new Map(Array.from(html.attributes).map((a) => [a.name, a.value]));
    const bodyBefore = document.body.innerHTML;
    reload();
    const after = new Map(Array.from(html.attributes).map((a) => [a.name, a.value]));
    before.delete("data-theme");
    after.delete("data-theme");
    expect(after).toEqual(before);
    expect(document.body.innerHTML).toBe(bodyBefore);
    expect(localStorage.getItem(THEME_KEY)).toBe("kiri");
  });
});

describe("ThemeSelect", () => {
  it("is a native select named Theme with the 12 options grouped Light and Dark", () => {
    applyTheme("washi");
    render(<ThemeSelect />);
    const sel = screen.getByRole("combobox", { name: "Theme" });
    expect(sel.tagName).toBe("SELECT");
    const groups = sel.querySelectorAll("optgroup");
    expect(Array.from(groups).map((g) => g.getAttribute("label"))).toEqual(["Light", "Dark"]);
    const read = (g: Element) =>
      Array.from(g.querySelectorAll("option")).map((o) => [o.value, (o.textContent ?? "").trim()]);
    expect(read(groups[0]!)).toEqual(LIGHT.map(([id, l]) => [id, l]));
    expect(read(groups[1]!)).toEqual(DARK.map(([id, l]) => [id, l]));
    expect(within(sel).getAllByRole("option")).toHaveLength(12);
  });

  it("selects the current theme", () => {
    applyTheme("gece");
    render(<ThemeSelect />);
    expect(screen.getByRole("combobox", { name: "Theme" })).toHaveValue("gece");
    expect(screen.getByRole("option", { name: "Gece" })).toHaveProperty("selected", true);
  });

  it("choosing Sumi switches the page and remembers it", async () => {
    const u = userEvent.setup();
    applyTheme("washi");
    render(<ThemeSelect />);
    await u.selectOptions(screen.getByRole("combobox", { name: "Theme" }), "Sumi");
    expect(html.getAttribute("data-theme")).toBe("sumi");
    expect(localStorage.getItem(THEME_KEY)).toBe("sumi");
    expect(screen.getByRole("combobox", { name: "Theme" })).toHaveValue("sumi");
  });

  it("an unknown stored value shows Washi and the select still works", async () => {
    const u = userEvent.setup();
    localStorage.setItem(THEME_KEY, "neon");
    reload();
    render(<ThemeSelect />);
    const sel = screen.getByRole("combobox", { name: "Theme" });
    expect(sel).toHaveValue("washi");
    await u.selectOptions(sel, "Kami · color-blind");
    expect(html.getAttribute("data-theme")).toBe("kami-cb");
    expect(localStorage.getItem(THEME_KEY)).toBe("kami-cb");
  });

  it("with a storage that throws it shows Washi and still switches the page", async () => {
    const u = userEvent.setup();
    brokenStorage();
    reload();
    render(<ThemeSelect />);
    const sel = screen.getByRole("combobox", { name: "Theme" });
    expect(sel).toHaveValue("washi");
    await u.selectOptions(sel, "Urushi");
    expect(html.getAttribute("data-theme")).toBe("urushi");
    expect(sel).toHaveValue("urushi");
  });

  // A new select (page change, layout switch) must take the page's theme, not re-read storage:
  // storage here still says Washi or nothing, so a re-read would push Washi back onto the page.
  it("a choice holds across a remount when storage is blocked", async () => {
    const u = userEvent.setup();
    brokenStorage();
    reload();
    const first = render(<ThemeSelect />);
    await u.selectOptions(screen.getByRole("combobox", { name: "Theme" }), "Sumi");
    expect(html.getAttribute("data-theme")).toBe("sumi");
    first.unmount();
    render(<ThemeSelect />);
    expect(html.getAttribute("data-theme")).toBe("sumi");
    expect(screen.getByRole("combobox", { name: "Theme" })).toHaveValue("sumi");
  });

  it("a choice holds across a remount when only writing to storage fails", async () => {
    const u = userEvent.setup();
    localStorage.setItem(THEME_KEY, "washi");
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("quota", "QuotaExceededError");
    });
    reload();
    const first = render(<ThemeSelect />);
    await u.selectOptions(screen.getByRole("combobox", { name: "Theme" }), "Gece");
    expect(html.getAttribute("data-theme")).toBe("gece");
    expect(localStorage.getItem(THEME_KEY)).toBe("washi");
    first.unmount();
    render(<ThemeSelect />);
    expect(html.getAttribute("data-theme")).toBe("gece");
    expect(screen.getByRole("combobox", { name: "Theme" })).toHaveValue("gece");
  });
});

describe("theme in the running app", () => {
  it("survives a reload: the stored theme is the page's and the select's", async () => {
    localStorage.setItem(THEME_KEY, "kiri-cb");
    reload();
    renderPage({ path: "/environments" });
    await until(themeSelect);
    expect(html.getAttribute("data-theme")).toBe("kiri-cb");
    for (const s of screen.getAllByRole("combobox", { name: "Theme" })) expect(s).toHaveValue("kiri-cb");
  });

  it("choosing a theme on the Environments page switches the whole page", async () => {
    const u = userEvent.setup();
    reload();
    renderPage({ path: "/environments" });
    await until(themeSelect);
    await u.selectOptions(themeSelect(), "Sumi");
    expect(html.getAttribute("data-theme")).toBe("sumi");
    expect(localStorage.getItem(THEME_KEY)).toBe("sumi");
    // One theme per screen: no element below <html> carries its own theme.
    expect(document.body.querySelector("[data-theme]")).toBeNull();
    expect(document.body.hasAttribute("data-theme")).toBe(false);
  });

  it("follows another tab through the storage event", async () => {
    reload();
    renderPage({ path: "/environments" });
    await until(themeSelect);
    expect(html.getAttribute("data-theme")).toBe("washi");
    await act(async () => {
      localStorage.setItem(THEME_KEY, "gece");
      window.dispatchEvent(
        new StorageEvent("storage", { key: THEME_KEY, oldValue: "washi", newValue: "gece", storageArea: localStorage }),
      );
    });
    await until(() => expect(html.getAttribute("data-theme")).toBe("gece"));
    for (const s of screen.getAllByRole("combobox", { name: "Theme" })) expect(s).toHaveValue("gece");
  });

  it("follows another tab on an environment page too", async () => {
    reload();
    renderPage({ path: "/e/kinds" });
    await until(themeSelect);
    await act(async () => {
      localStorage.setItem(THEME_KEY, "urushi-cb");
      window.dispatchEvent(
        new StorageEvent("storage", { key: THEME_KEY, oldValue: null, newValue: "urushi-cb", storageArea: localStorage }),
      );
    });
    await until(() => expect(html.getAttribute("data-theme")).toBe("urushi-cb"));
    expect(themeSelect()).toHaveValue("urushi-cb");
  });
});
