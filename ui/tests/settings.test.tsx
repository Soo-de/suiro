import "@testing-library/jest-dom/vitest";
import { act, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderPage, until, where } from "./environments-helpers";
import { testOverviewSetup } from "./overview-helpers";

testOverviewSetup();

const html = document.documentElement;
const KEY = "suiro.appearance";
const stored = (): unknown => {
  const raw = localStorage.getItem(KEY);
  return raw === null ? null : JSON.parse(raw);
};

const os = { dark: false, listeners: new Set<(e: { matches: boolean }) => void>() };
function stubMatchMedia(): void {
  os.dark = false;
  os.listeners.clear();
  vi.stubGlobal("matchMedia", (query: string) => {
    const q = query.replace(/\s+/g, "");
    const dark = q.includes("prefers-color-scheme:dark");
    const light = q.includes("prefers-color-scheme:light");
    const add = (l: (e: { matches: boolean }) => void) => {
      if (dark) os.listeners.add(l);
      if (light) os.listeners.add((e) => l({ matches: !e.matches }));
    };
    return {
      media: query,
      get matches() {
        return dark ? os.dark : light ? !os.dark : false;
      },
      onchange: null,
      addEventListener: (_: string, l: (e: { matches: boolean }) => void) => add(l),
      removeEventListener: () => {},
      addListener: add,
      removeListener: () => {},
      dispatchEvent: () => true,
    } as unknown as MediaQueryList;
  });
}
function setOs(dark: boolean): void {
  os.dark = dark;
  for (const l of [...os.listeners]) l({ matches: dark });
}

async function settings(): Promise<void> {
  renderPage({ path: "/settings" });
  await until(() => screen.getByRole("heading", { level: 1, name: "Settings" }));
}

/** A named radio group: role="radiogroup", or a native fieldset with a legend (role "group"). */
const radioGroup = (name: string): HTMLElement =>
  screen.queryByRole("radiogroup", { name }) ?? screen.getByRole("group", { name });
const radio = (name: RegExp | string): HTMLInputElement => screen.getByRole("radio", { name }) as HTMLInputElement;
const cb = (): HTMLElement => screen.getByRole("switch", { name: "Color-blind statuses" });

beforeEach(() => {
  html.setAttribute("data-theme", "washi");
  stubMatchMedia();
});
afterEach(() => {
  vi.unstubAllGlobals();
});

describe("settings page", () => {
  it("has an h1 Settings, a back link to all environments and an Appearance section", async () => {
    const u = userEvent.setup();
    await settings();
    expect(screen.getByRole("heading", { name: "Appearance" })).toBeInTheDocument();
    const back = screen.getByRole("link", { name: "All environments" });
    expect(back).toHaveAttribute("href", "/environments");
    await u.click(back);
    await until(() => expect(where()).toBe("/environments"));
  });

  it("carries the version label, mode toggle and settings link like the Environments page", async () => {
    await settings();
    expect(screen.getAllByRole("button", { name: "Switch to dark mode" }).length).toBeGreaterThan(0);
    expect(screen.getAllByRole("link", { name: "Settings" }).length).toBeGreaterThan(0);
    expect(document.body.textContent).toContain("v0.1.0");
  });

  it("Theme is three radio cards with their character words; Washi is checked by default", async () => {
    await settings();
    const group = radioGroup("Theme");
    const radios = within(group).getAllByRole("radio");
    expect(radios).toHaveLength(3);
    const cards: [RegExp, string][] = [
      [/Washi/, "Soft"],
      [/Kami/, "Crisp"],
      [/Kiri/, "Cool"],
    ];
    radios.forEach((r, i) => {
      const [name, word] = cards[i]!;
      expect(r).toHaveAccessibleName(name);
      const label = r.closest("label") ?? group.querySelector(`[for="${r.id}"]`) ?? r.parentElement!;
      expect(label.textContent).toContain(word);
    });
    expect(radio(/Washi/)).toBeChecked();
    expect(radio(/Kami/)).not.toBeChecked();
    expect(radio(/Kiri/)).not.toBeChecked();
  });

  it("each theme card shows a light and a dark swatch scoped to the pair's tokens", async () => {
    await settings();
    const group = radioGroup("Theme");
    const pairs: [RegExp, string, string][] = [
      [/Washi/, "washi", "sumi"],
      [/Kami/, "kami", "urushi"],
      [/Kiri/, "kiri", "gece"],
    ];
    for (const [name, light, dark] of pairs) {
      const r = within(group).getByRole("radio", { name });
      // The card is the smallest ancestor of the radio that holds swatches.
      let card: HTMLElement | null = r.parentElement;
      while (card && card !== group && !card.querySelector("[data-theme]")) card = card.parentElement;
      expect(card && card !== group).toBe(true);
      const ids = Array.from(card!.querySelectorAll("[data-theme]")).map((e) => e.getAttribute("data-theme"));
      expect(ids).toContain(light);
      expect(ids).toContain(dark);
      for (const id of ids) expect([light, dark, light + "-cb", dark + "-cb"]).toContain(id);
    }
  });

  it("choosing Kami applies at once and is stored", async () => {
    const u = userEvent.setup();
    await settings();
    await u.click(radio(/Kami/));
    expect(html.getAttribute("data-theme")).toBe("kami");
    expect(stored()).toEqual({ family: "kami", mode: "light", colorBlind: false });
    expect(radio(/Kami/)).toBeChecked();
    expect(radio(/Washi/)).not.toBeChecked();
  });

  it("Mode is a radio group Light / Dark / System with Light checked by default", async () => {
    await settings();
    const group = radioGroup("Mode");
    expect(within(group).getAllByRole("radio")).toHaveLength(3);
    expect(within(group).getByRole("radio", { name: "Light" })).toBeChecked();
    expect(within(group).getByRole("radio", { name: "Dark" })).not.toBeChecked();
    expect(within(group).getByRole("radio", { name: "System" })).not.toBeChecked();
  });

  it("Dark applies the family's dark theme at once", async () => {
    const u = userEvent.setup();
    localStorage.setItem(KEY, JSON.stringify({ family: "kiri", mode: "light", colorBlind: false }));
    await settings();
    await u.click(radio("Dark"));
    expect(html.getAttribute("data-theme")).toBe("gece");
    expect(stored()).toEqual({ family: "kiri", mode: "dark", colorBlind: false });
    // The mode toggle on the page follows.
    await until(() => expect(screen.getAllByRole("button", { name: "Switch to light mode" }).length).toBeGreaterThan(0));
  });

  it("System follows the OS, including a live change", async () => {
    const u = userEvent.setup();
    await settings();
    os.dark = true;
    await u.click(radio("System"));
    expect(html.getAttribute("data-theme")).toBe("sumi");
    expect(stored()).toEqual({ family: "washi", mode: "system", colorBlind: false });
    act(() => setOs(false));
    await until(() => expect(html.getAttribute("data-theme")).toBe("washi"));
    act(() => setOs(true));
    await until(() => expect(html.getAttribute("data-theme")).toBe("sumi"));
    expect(radio("System")).toBeChecked();
  });

  it("changing the family keeps the mode", async () => {
    const u = userEvent.setup();
    localStorage.setItem(KEY, JSON.stringify({ family: "washi", mode: "dark", colorBlind: true }));
    await settings();
    expect(html.getAttribute("data-theme")).toBe("sumi-cb");
    await u.click(radio(/Kami/));
    expect(html.getAttribute("data-theme")).toBe("urushi-cb");
    expect(stored()).toEqual({ family: "kami", mode: "dark", colorBlind: true });
  });

  it("Color-blind statuses is a switch with its help line; toggling applies at once", async () => {
    const u = userEvent.setup();
    await settings();
    expect(cb()).not.toBeChecked();
    expect(document.body.textContent).toContain("Statuses use the Okabe-Ito colors; shapes and labels stay.");
    await u.click(cb());
    expect(html.getAttribute("data-theme")).toBe("washi-cb");
    expect(stored()).toEqual({ family: "washi", mode: "light", colorBlind: true });
    expect(cb()).toBeChecked();
    await u.click(cb());
    expect(html.getAttribute("data-theme")).toBe("washi");
    expect(stored()).toEqual({ family: "washi", mode: "light", colorBlind: false });
  });

  it("shows the stored choices", async () => {
    localStorage.setItem(KEY, JSON.stringify({ family: "kiri", mode: "system", colorBlind: true }));
    await settings();
    expect(radio(/Kiri/)).toBeChecked();
    expect(radio("System")).toBeChecked();
    expect(cb()).toBeChecked();
  });

  it("follows another tab through the storage event", async () => {
    await settings();
    const next = JSON.stringify({ family: "kami", mode: "dark", colorBlind: true });
    await act(async () => {
      localStorage.setItem(KEY, next);
      window.dispatchEvent(new StorageEvent("storage", { key: KEY, oldValue: null, newValue: next, storageArea: localStorage }));
    });
    await until(() => expect(html.getAttribute("data-theme")).toBe("urushi-cb"));
    expect(radio(/Kami/)).toBeChecked();
    expect(radio("Dark")).toBeChecked();
    expect(cb()).toBeChecked();
  });

  it("with storage blocked, choices still apply", async () => {
    const u = userEvent.setup();
    const boom = () => {
      throw new DOMException("denied", "SecurityError");
    };
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(boom);
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(boom);
    await settings();
    await u.click(radio(/Kiri/));
    await u.click(radio("Dark"));
    await u.click(cb());
    expect(html.getAttribute("data-theme")).toBe("gece-cb");
  });

  it("is listed nowhere but the gear: an environment page has one link to it, outside the Pages list", async () => {
    renderPage({ path: "/e/kinds" });
    const nav = await until(() => screen.getByRole("navigation", { name: "Pages" }));
    await until(() => within(nav).getByRole("link", { name: "Overview" }));
    expect(within(nav).getAllByRole("link")).toHaveLength(1);
    const toSettings = screen.getAllByRole("link").filter((l) => l.getAttribute("href") === "/settings");
    expect(toSettings).toHaveLength(1);
    expect(toSettings[0]).toHaveAccessibleName("Settings");
  });
});
