import "@testing-library/jest-dom/vitest";
import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderPage, until, where } from "./environments-helpers";
import { testOverviewH1, testOverviewSetup } from "./overview-helpers";

testOverviewSetup();

const html = document.documentElement;
const KEY = "suiro.appearance";
const LEGACY = "suiro.theme";

type Appearance = { family: "washi" | "kami" | "kiri"; mode: "light" | "dark" | "system"; colorBlind: boolean };
const store = (a: Appearance): void => localStorage.setItem(KEY, JSON.stringify(a));
const stored = (): unknown => {
  const raw = localStorage.getItem(KEY);
  return raw === null ? null : JSON.parse(raw);
};

/** A controllable prefers-color-scheme: `os.set(true)` turns the OS dark and fires change listeners. */
const os = {
  dark: false,
  listeners: new Set<(e: MediaQueryListEvent) => void>(),
  set(dark: boolean): void {
    this.dark = dark;
    for (const l of [...this.listeners]) l({ matches: dark, media: "(prefers-color-scheme: dark)" } as MediaQueryListEvent);
  },
};

function stubMatchMedia(): void {
  os.dark = false;
  os.listeners.clear();
  vi.stubGlobal("matchMedia", (query: string) => {
    const isDark = query.replace(/\s+/g, "").includes("prefers-color-scheme:dark");
    const isLight = query.replace(/\s+/g, "").includes("prefers-color-scheme:light");
    const mql = {
      media: query,
      get matches() {
        return isDark ? os.dark : isLight ? !os.dark : false;
      },
      onchange: null,
      addEventListener: (_: string, l: (e: MediaQueryListEvent) => void) => {
        if (isDark || isLight) os.listeners.add(isLight ? (e) => l({ ...e, matches: !e.matches }) : l);
      },
      removeEventListener: () => {},
      addListener: (l: (e: MediaQueryListEvent) => void) => {
        if (isDark || isLight) os.listeners.add(isLight ? (e) => l({ ...e, matches: !e.matches }) : l);
      },
      removeListener: () => {},
      dispatchEvent: () => true,
    };
    return mql as unknown as MediaQueryList;
  });
}

/** The inline scripts of index.html (no src), which run before the first paint. */
function inlineScripts(): string[] {
  const src = readFileSync(resolve(__dirname, "../index.html"), "utf8");
  const doc = new DOMParser().parseFromString(src, "text/html");
  return Array.from(doc.querySelectorAll("script:not([src])")).map((s) => s.textContent ?? "");
}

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
  vi.spyOn(Storage.prototype, "removeItem").mockImplementation(boom);
}

const toggle = (): HTMLElement => screen.getAllByRole("button", { name: /^Switch to (dark|light) mode$/ })[0]!;
const toggles = (): HTMLElement[] => screen.getAllByRole("button", { name: /^Switch to (dark|light) mode$/ });

async function envPage(): Promise<void> {
  renderPage({ path: "/environments" });
  await until(toggle);
}

beforeEach(() => {
  html.removeAttribute("data-theme");
  stubMatchMedia();
});
afterEach(() => {
  vi.unstubAllGlobals();
});

describe("early appearance script in index.html", () => {
  it("exists and reads suiro.appearance", () => {
    expect(inlineScripts().some((s) => s.includes(KEY))).toBe(true);
  });

  it("defaults to washi with nothing stored", () => {
    reload();
    expect(html.getAttribute("data-theme")).toBe("washi");
  });

  it.each([
    [{ family: "washi", mode: "light", colorBlind: false }, "washi"],
    [{ family: "washi", mode: "dark", colorBlind: false }, "sumi"],
    [{ family: "kami", mode: "light", colorBlind: false }, "kami"],
    [{ family: "kami", mode: "dark", colorBlind: false }, "urushi"],
    [{ family: "kiri", mode: "light", colorBlind: false }, "kiri"],
    [{ family: "kiri", mode: "dark", colorBlind: false }, "gece"],
    [{ family: "washi", mode: "dark", colorBlind: true }, "sumi-cb"],
    [{ family: "kami", mode: "light", colorBlind: true }, "kami-cb"],
    [{ family: "kiri", mode: "dark", colorBlind: true }, "gece-cb"],
  ] as const)("%j paints %s", (a, id) => {
    store(a);
    reload();
    expect(html.getAttribute("data-theme")).toBe(id);
  });

  it("system mode follows prefers-color-scheme", () => {
    store({ family: "kami", mode: "system", colorBlind: false });
    os.dark = true;
    reload();
    expect(html.getAttribute("data-theme")).toBe("urushi");
    os.dark = false;
    reload();
    expect(html.getAttribute("data-theme")).toBe("kami");
  });

  it.each([
    ["broken JSON", "{nope"],
    ["an unknown family", JSON.stringify({ family: "neon", mode: "dark", colorBlind: false })],
    ["an unknown mode", JSON.stringify({ family: "kiri", mode: "dusk", colorBlind: false })],
    ["a non-object", JSON.stringify("sumi")],
    ["an injected id", JSON.stringify({ family: 'washi"]', mode: "light", colorBlind: false })],
  ])("falls back to washi for %s", (_, raw) => {
    localStorage.setItem(KEY, raw);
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
    store({ family: "kiri", mode: "dark", colorBlind: true });
    const before = new Map(Array.from(html.attributes).map((a) => [a.name, a.value]));
    const bodyBefore = document.body.innerHTML;
    reload();
    const after = new Map(Array.from(html.attributes).map((a) => [a.name, a.value]));
    before.delete("data-theme");
    after.delete("data-theme");
    expect(after).toEqual(before);
    expect(document.body.innerHTML).toBe(bodyBefore);
  });
});

describe("every theme id the model can produce has tokens", () => {
  it("tokens.css has a block for all 12 ids", () => {
    const css = readFileSync(resolve(__dirname, "../src/theme/tokens.css"), "utf8");
    for (const id of ["washi", "sumi", "kami", "urushi", "kiri", "gece"]) {
      expect(css).toContain(`[data-theme="${id}"]`);
      expect(css).toContain(`[data-theme="${id}-cb"]`);
    }
  });
});

describe("mode toggle", () => {
  it("the Theme select is gone", async () => {
    reload();
    await envPage();
    expect(screen.queryByRole("combobox", { name: "Theme" })).toBeNull();
  });

  it("in light mode it is named and titled 'Switch to dark mode'", async () => {
    reload();
    await envPage();
    for (const b of toggles()) {
      expect(b).toHaveAccessibleName("Switch to dark mode");
      expect(b).toHaveAttribute("title", "Switch to dark mode");
    }
  });

  it("flips Washi to Sumi, stores it and flips back", async () => {
    const u = userEvent.setup();
    reload();
    await envPage();
    await u.click(toggle());
    expect(html.getAttribute("data-theme")).toBe("sumi");
    expect(stored()).toEqual({ family: "washi", mode: "dark", colorBlind: false });
    await until(() => expect(toggle()).toHaveAccessibleName("Switch to light mode"));
    for (const b of toggles()) expect(b).toHaveAttribute("title", "Switch to light mode");
    await u.click(toggle());
    expect(html.getAttribute("data-theme")).toBe("washi");
    expect(stored()).toEqual({ family: "washi", mode: "light", colorBlind: false });
  });

  it("the choice survives a reload", async () => {
    const u = userEvent.setup();
    reload();
    const first = renderPage({ path: "/environments" });
    await until(toggle);
    await u.click(toggle());
    first.unmount();
    reload();
    expect(html.getAttribute("data-theme")).toBe("sumi");
    await envPage();
    expect(html.getAttribute("data-theme")).toBe("sumi");
    expect(toggle()).toHaveAccessibleName("Switch to light mode");
  });

  it.each([
    [{ family: "kami", mode: "light", colorBlind: false }, "urushi"],
    [{ family: "kiri", mode: "dark", colorBlind: false }, "kiri"],
    [{ family: "kiri", mode: "light", colorBlind: true }, "gece-cb"],
    [{ family: "washi", mode: "dark", colorBlind: true }, "washi-cb"],
  ] as const)("from %j it switches to %s within the family, keeping color-blind", async (a, id) => {
    const u = userEvent.setup();
    store(a);
    reload();
    await envPage();
    await u.click(toggle());
    expect(html.getAttribute("data-theme")).toBe(id);
    expect(stored()).toEqual({ ...a, mode: a.mode === "light" ? "dark" : "light" });
  });

  it("from System it switches to the explicit opposite of what is shown", async () => {
    const u = userEvent.setup();
    os.dark = true;
    store({ family: "washi", mode: "system", colorBlind: false });
    reload();
    await envPage();
    expect(html.getAttribute("data-theme")).toBe("sumi");
    expect(toggle()).toHaveAccessibleName("Switch to light mode");
    await u.click(toggle());
    expect(html.getAttribute("data-theme")).toBe("washi");
    expect(stored()).toEqual({ family: "washi", mode: "light", colorBlind: false });
  });

  it("from System in a light OS it switches to explicit dark", async () => {
    const u = userEvent.setup();
    os.dark = false;
    store({ family: "kiri", mode: "system", colorBlind: false });
    reload();
    await envPage();
    expect(html.getAttribute("data-theme")).toBe("kiri");
    await u.click(toggle());
    expect(html.getAttribute("data-theme")).toBe("gece");
    expect(stored()).toEqual({ family: "kiri", mode: "dark", colorBlind: false });
  });

  it("is on an environment page, once, and works there", async () => {
    const u = userEvent.setup();
    reload();
    renderPage({ path: "/e/kinds" });
    await until(() => testOverviewH1("Overview"));
    const b = screen.getByRole("button", { name: "Switch to dark mode" });
    await u.click(b);
    expect(html.getAttribute("data-theme")).toBe("sumi");
  });

  it("one theme per screen: no element of the Environments page carries its own data-theme", async () => {
    const u = userEvent.setup();
    reload();
    await envPage();
    await u.click(toggle());
    expect(document.body.querySelector("[data-theme]")).toBeNull();
    expect(document.body.hasAttribute("data-theme")).toBe(false);
  });
});

describe("appearance in the running app", () => {
  it("unknown stored data shows the default and the toggle still works", async () => {
    const u = userEvent.setup();
    localStorage.setItem(KEY, "{broken");
    reload();
    await envPage();
    expect(html.getAttribute("data-theme")).toBe("washi");
    expect(toggle()).toHaveAccessibleName("Switch to dark mode");
    await u.click(toggle());
    expect(html.getAttribute("data-theme")).toBe("sumi");
    expect(stored()).toEqual({ family: "washi", mode: "dark", colorBlind: false });
  });

  it.each([
    ["gece-cb", { family: "kiri", mode: "dark", colorBlind: true }, "gece-cb"],
    ["kami", { family: "kami", mode: "light", colorBlind: false }, "kami"],
    ["sumi", { family: "washi", mode: "dark", colorBlind: false }, "sumi"],
    ["urushi-cb", { family: "kami", mode: "dark", colorBlind: true }, "urushi-cb"],
  ] as const)("migrates a legacy suiro.theme %s once and removes it", async (legacy, want, id) => {
    localStorage.setItem(LEGACY, legacy);
    reload();
    await envPage();
    await until(() => expect(html.getAttribute("data-theme")).toBe(id));
    expect(stored()).toEqual(want);
    expect(localStorage.getItem(LEGACY)).toBeNull();
  });

  it("an unknown legacy id migrates to nothing and leaves the default", async () => {
    localStorage.setItem(LEGACY, "neon");
    reload();
    await envPage();
    expect(html.getAttribute("data-theme")).toBe("washi");
    expect(localStorage.getItem(LEGACY)).toBeNull();
  });

  it("a stored appearance wins over a leftover legacy id", async () => {
    store({ family: "kiri", mode: "light", colorBlind: false });
    localStorage.setItem(LEGACY, "sumi");
    reload();
    await envPage();
    expect(html.getAttribute("data-theme")).toBe("kiri");
    expect(stored()).toEqual({ family: "kiri", mode: "light", colorBlind: false });
  });

  it("System mode follows a live OS change", async () => {
    store({ family: "kami", mode: "system", colorBlind: true });
    reload();
    await envPage();
    expect(html.getAttribute("data-theme")).toBe("kami-cb");
    act(() => os.set(true));
    await until(() => expect(html.getAttribute("data-theme")).toBe("urushi-cb"));
    expect(toggle()).toHaveAccessibleName("Switch to light mode");
    act(() => os.set(false));
    await until(() => expect(html.getAttribute("data-theme")).toBe("kami-cb"));
    expect(stored()).toEqual({ family: "kami", mode: "system", colorBlind: true });
  });

  it("an explicit mode ignores OS changes", async () => {
    store({ family: "washi", mode: "light", colorBlind: false });
    reload();
    await envPage();
    act(() => os.set(true));
    await new Promise((r) => setTimeout(r, 50));
    expect(html.getAttribute("data-theme")).toBe("washi");
  });

  it("follows another tab through the storage event", async () => {
    reload();
    await envPage();
    const next = JSON.stringify({ family: "kiri", mode: "dark", colorBlind: false });
    await act(async () => {
      localStorage.setItem(KEY, next);
      window.dispatchEvent(new StorageEvent("storage", { key: KEY, oldValue: null, newValue: next, storageArea: localStorage }));
    });
    await until(() => expect(html.getAttribute("data-theme")).toBe("gece"));
    expect(toggle()).toHaveAccessibleName("Switch to light mode");
  });

  it("follows another tab on an environment page too", async () => {
    reload();
    renderPage({ path: "/e/kinds" });
    await until(() => testOverviewH1("Overview"));
    const next = JSON.stringify({ family: "washi", mode: "dark", colorBlind: true });
    await act(async () => {
      localStorage.setItem(KEY, next);
      window.dispatchEvent(new StorageEvent("storage", { key: KEY, oldValue: null, newValue: next, storageArea: localStorage }));
    });
    await until(() => expect(html.getAttribute("data-theme")).toBe("sumi-cb"));
  });

  it("with storage blocked the toggle still switches the page", async () => {
    const u = userEvent.setup();
    brokenStorage();
    reload();
    await envPage();
    expect(html.getAttribute("data-theme")).toBe("washi");
    await u.click(toggle());
    expect(html.getAttribute("data-theme")).toBe("sumi");
  });

  // A remount (page change, layout switch) must keep the in-memory choice, not re-read storage.
  it("with storage blocked a choice holds across a remount", async () => {
    const u = userEvent.setup();
    brokenStorage();
    reload();
    const first = renderPage({ path: "/environments" });
    await until(toggle);
    await u.click(toggle());
    expect(html.getAttribute("data-theme")).toBe("sumi");
    first.unmount();
    await envPage();
    expect(html.getAttribute("data-theme")).toBe("sumi");
    expect(toggle()).toHaveAccessibleName("Switch to light mode");
  });

  it("when only writing fails a choice holds across a remount", async () => {
    const u = userEvent.setup();
    store({ family: "washi", mode: "light", colorBlind: false });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("quota", "QuotaExceededError");
    });
    reload();
    const first = renderPage({ path: "/environments" });
    await until(toggle);
    await u.click(toggle());
    expect(html.getAttribute("data-theme")).toBe("sumi");
    first.unmount();
    await envPage();
    expect(html.getAttribute("data-theme")).toBe("sumi");
  });
});

describe("settings link", () => {
  it("is a gear link named Settings to /settings on the Environments page", async () => {
    const u = userEvent.setup();
    reload();
    await envPage();
    const links = screen.getAllByRole("link", { name: "Settings" });
    expect(links.length).toBeGreaterThan(0);
    for (const l of links) expect(l).toHaveAttribute("href", "/settings");
    await u.click(links[0]!);
    await until(() => expect(where()).toBe("/settings"));
  });

  it("is on an environment page, once", async () => {
    const u = userEvent.setup();
    reload();
    renderPage({ path: "/e/kinds" });
    await until(() => testOverviewH1("Overview"));
    const l = screen.getByRole("link", { name: "Settings" });
    expect(l).toHaveAttribute("href", "/settings");
    await u.click(l);
    await until(() => expect(where()).toBe("/settings"));
  });
});
