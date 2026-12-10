export type ThemeId =
  | "washi"
  | "washi-cb"
  | "kami"
  | "kami-cb"
  | "kiri"
  | "kiri-cb"
  | "sumi"
  | "sumi-cb"
  | "gece"
  | "gece-cb"
  | "urushi"
  | "urushi-cb";

export const THEME_KEY = "suiro.theme";
export const DEFAULT_THEME: ThemeId = "washi";

/** Every theme in menu order: the light ones first, each followed by its color-blind variant. */
export const THEMES: readonly { id: ThemeId; label: string; dark: boolean }[] = [
  { id: "washi", label: "Washi", dark: false },
  { id: "washi-cb", label: "Washi · color-blind", dark: false },
  { id: "kami", label: "Kami", dark: false },
  { id: "kami-cb", label: "Kami · color-blind", dark: false },
  { id: "kiri", label: "Kiri", dark: false },
  { id: "kiri-cb", label: "Kiri · color-blind", dark: false },
  { id: "sumi", label: "Sumi", dark: true },
  { id: "sumi-cb", label: "Sumi · color-blind", dark: true },
  { id: "gece", label: "Gece", dark: true },
  { id: "gece-cb", label: "Gece · color-blind", dark: true },
  { id: "urushi", label: "Urushi", dark: true },
  { id: "urushi-cb", label: "Urushi · color-blind", dark: true },
];

export function isThemeId(value: unknown): value is ThemeId {
  return THEMES.some((t) => t.id === value);
}

/** The stored theme if it is a known id; a missing or unknown value or a storage error gives DEFAULT_THEME. */
export function readTheme(): ThemeId {
  try {
    const stored = window.localStorage.getItem(THEME_KEY);
    return isThemeId(stored) ? stored : DEFAULT_THEME;
  } catch {
    return DEFAULT_THEME;
  }
}

/**
 * The theme the page shows now. `<html data-theme>` is the page's own record of it, so a choice holds across pages
 * and window sizes even when storage is blocked; before anything set it, the stored theme.
 */
export function currentTheme(): ThemeId {
  const shown = document.documentElement.getAttribute("data-theme");
  return isThemeId(shown) ? shown : readTheme();
}

const listeners = new Set<(id: ThemeId) => void>();

/** Calls `listener` whenever the theme changes, here or in another tab; returns the unsubscribe function. */
export function subscribeTheme(listener: (id: ThemeId) => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

function show(id: ThemeId) {
  document.documentElement.setAttribute("data-theme", id);
  for (const listener of listeners) listener(id);
}

/** Switches the whole page to `id` and remembers it; when storage fails the page still switches. */
export function applyTheme(id: ThemeId): void {
  show(id);
  try {
    window.localStorage.setItem(THEME_KEY, id);
  } catch {
    // Not remembered (private mode, quota or blocked storage); the choice holds until the page reloads.
  }
}

// Another tab chose a theme: follow it without writing it back.
if (typeof window !== "undefined") {
  window.addEventListener("storage", (e) => {
    if (e.key === THEME_KEY && isThemeId(e.newValue)) show(e.newValue);
  });
}
