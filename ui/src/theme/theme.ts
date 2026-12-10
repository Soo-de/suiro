import { useEffect, useSyncExternalStore } from "react";

export type Family = "washi" | "kami" | "kiri";
export type Mode = "light" | "dark" | "system";
export type BaseThemeId = "washi" | "kami" | "kiri" | "sumi" | "gece" | "urushi";
export type ThemeId = BaseThemeId | `${BaseThemeId}-cb`;

export interface Appearance {
  family: Family;
  mode: Mode;
  colorBlind: boolean;
}

export const APPEARANCE_KEY = "suiro.appearance";
/** The single theme id stored before the appearance model; migrated once, then removed. */
export const LEGACY_THEME_KEY = "suiro.theme";
export const DEFAULT_APPEARANCE: Appearance = Object.freeze({ family: "washi", mode: "light", colorBlind: false });

/** The three theme families, each a fixed light/dark pair. */
export const FAMILIES: readonly { id: Family; label: string; character: string; light: BaseThemeId; dark: BaseThemeId }[] = [
  { id: "washi", label: "Washi", character: "Soft", light: "washi", dark: "sumi" },
  { id: "kami", label: "Kami", character: "Crisp", light: "kami", dark: "urushi" },
  { id: "kiri", label: "Kiri", character: "Cool", light: "kiri", dark: "gece" },
];

export const MODES: readonly Mode[] = ["light", "dark", "system"];

const DARK_QUERY = "(prefers-color-scheme: dark)";

function isFamily(v: unknown): v is Family {
  return FAMILIES.some((f) => f.id === v);
}

function isMode(v: unknown): v is Mode {
  return MODES.includes(v as Mode);
}

/** Parses stored JSON; anything but a complete, known appearance gives null. */
export function parseAppearance(raw: string | null): Appearance | null {
  if (raw === null) return null;
  try {
    const v: unknown = JSON.parse(raw);
    if (typeof v !== "object" || v === null) return null;
    const { family, mode, colorBlind } = v as Record<string, unknown>;
    if (!isFamily(family) || !isMode(mode) || typeof colorBlind !== "boolean") return null;
    return { family, mode, colorBlind };
  } catch {
    return null;
  }
}

/** The appearance a single theme id stands for (its family, its mode, its -cb); null for an unknown id. */
export function appearanceOfTheme(id: string | null): Appearance | null {
  const m = /^(washi|kami|kiri|sumi|gece|urushi)(-cb)?$/.exec(id ?? "");
  if (!m) return null;
  const colorBlind = m[2] !== undefined;
  for (const f of FAMILIES) {
    if (f.light === m[1]) return { family: f.id, mode: "light", colorBlind };
    if (f.dark === m[1]) return { family: f.id, mode: "dark", colorBlind };
  }
  return null;
}

function systemDark(): boolean {
  return typeof window.matchMedia === "function" && window.matchMedia(DARK_QUERY).matches;
}

/** Whether `a` shows its family's dark theme; `system` resolves through `prefers-color-scheme`. */
export function isDark(a: Appearance, osDark: boolean = systemDark()): boolean {
  return a.mode === "dark" || (a.mode === "system" && osDark);
}

/** The `data-theme` id for `a`. */
export function themeFor(a: Appearance, osDark: boolean = systemDark()): ThemeId {
  const f = FAMILIES.find((x) => x.id === a.family);
  const base = f === undefined ? "washi" : isDark(a, osDark) ? f.dark : f.light;
  return a.colorBlind ? `${base}-cb` : base;
}

// The page's own copy, used while storage cannot be read or did not take the last write. It holds only while it
// matches what <html data-theme> shows, so the page stays the record; a `system` mode needs this copy.
let memory: Appearance | null = null;
// What storage held when a write failed: while it still holds that, the page's copy wins.
let unwritten: { raw: string | null } | null = null;

function same(a: Appearance, b: Appearance): boolean {
  return a.family === b.family && a.mode === b.mode && a.colorBlind === b.colorBlind;
}

// One object per value, so useSyncExternalStore sees a stable snapshot.
function remember(a: Appearance): Appearance {
  if (memory === null || !same(memory, a)) memory = a;
  return memory;
}

// The stored appearance, else a legacy theme id migrated once, else the default; throws when storage is unavailable.
function readStored(raw: string | null): Appearance {
  const stored = parseAppearance(raw);
  if (stored) return stored;
  const legacy = window.localStorage.getItem(LEGACY_THEME_KEY);
  if (legacy === null) return DEFAULT_APPEARANCE;
  const migrated = appearanceOfTheme(legacy) ?? DEFAULT_APPEARANCE;
  try {
    window.localStorage.setItem(APPEARANCE_KEY, JSON.stringify(migrated));
    window.localStorage.removeItem(LEGACY_THEME_KEY);
  } catch {
    // Not migrated in storage; the migrated value still applies.
  }
  return migrated;
}

function pageAppearance(): Appearance {
  const shown = document.documentElement.getAttribute("data-theme");
  if (memory && themeFor(memory) === shown) return memory;
  return remember(appearanceOfTheme(shown) ?? DEFAULT_APPEARANCE);
}

/** The appearance in force: the stored one, else the page's own (see `memory`); unknown data gives the default. */
export function currentAppearance(): Appearance {
  let raw: string | null;
  try {
    raw = window.localStorage.getItem(APPEARANCE_KEY);
  } catch {
    return pageAppearance();
  }
  if (unwritten && unwritten.raw === raw) return pageAppearance();
  unwritten = null;
  try {
    return remember(readStored(raw));
  } catch {
    return pageAppearance();
  }
}

/** The theme id the page shows for the current appearance. */
export function currentTheme(): ThemeId {
  return themeFor(currentAppearance());
}

const listeners = new Set<() => void>();

/** Calls `listener` when the appearance or the OS color scheme changes; returns the unsubscribe function. */
export function subscribeAppearance(listener: () => void): () => void {
  listeners.add(listener);
  // A `system` mode follows the OS color scheme while the page is open.
  const os = typeof window.matchMedia === "function" ? window.matchMedia(DARK_QUERY) : null;
  const onOs = () => {
    document.documentElement.setAttribute("data-theme", currentTheme());
    listener();
  };
  os?.addEventListener?.("change", onOs);
  return () => {
    listeners.delete(listener);
    os?.removeEventListener?.("change", onOs);
  };
}

function show(): void {
  document.documentElement.setAttribute("data-theme", currentTheme());
  for (const listener of listeners) listener();
}

/** Applies `a` to the whole page at once and stores it; when storage fails the page still follows it. */
export function setAppearance(a: Appearance): void {
  remember(a);
  document.documentElement.setAttribute("data-theme", themeFor(a));
  try {
    window.localStorage.setItem(APPEARANCE_KEY, JSON.stringify(a));
    window.localStorage.removeItem(LEGACY_THEME_KEY);
    unwritten = null;
  } catch {
    let raw: string | null = null;
    try {
      raw = window.localStorage.getItem(APPEARANCE_KEY);
    } catch {
      // Unreadable as well; reads fall back to the page's copy anyway.
    }
    unwritten = { raw };
  }
  show();
}

/** Flips between the family's light and dark; from `system`, to the explicit opposite of what is shown. */
export function toggleMode(): void {
  const a = currentAppearance();
  setAppearance({ ...a, mode: isDark(a) ? "light" : "dark" });
}

/** The current appearance and the theme it shows; keeps <html data-theme> in step. */
export function useAppearance(): { appearance: Appearance; theme: ThemeId } {
  const appearance = useSyncExternalStore(subscribeAppearance, currentAppearance);
  const theme = useSyncExternalStore(subscribeAppearance, currentTheme);
  useEffect(() => {
    document.documentElement.setAttribute("data-theme", theme);
  }, [theme]);
  return { appearance, theme };
}

if (typeof window !== "undefined") {
  // Another tab changed the appearance: follow it without writing it back.
  window.addEventListener("storage", (e) => {
    if (e.key !== APPEARANCE_KEY) return;
    remember(parseAppearance(e.newValue) ?? DEFAULT_APPEARANCE);
    show();
  });
}
