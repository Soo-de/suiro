import { useEffect, useSyncExternalStore } from "react";
import { THEMES, applyTheme, currentTheme, isThemeId, subscribeTheme } from "../theme/theme";
import "./app-meta.css";

const GROUPS = [
  { label: "Light", dark: false },
  { label: "Dark", dark: true },
];

/** The theme menu: shows the current theme and switches the whole page on change. */
export function ThemeSelect() {
  const theme = useSyncExternalStore(subscribeTheme, currentTheme);
  useEffect(() => {
    // The same as the early script in index.html, for a page loaded without it.
    document.documentElement.setAttribute("data-theme", currentTheme());
  }, []);
  return (
    <select
      className="app-theme"
      aria-label="Theme"
      value={theme}
      onChange={(e) => {
        if (isThemeId(e.target.value)) applyTheme(e.target.value);
      }}
    >
      {GROUPS.map((g) => (
        <optgroup key={g.label} label={g.label}>
          {THEMES.filter((t) => t.dark === g.dark).map((t) => (
            <option key={t.id} value={t.id}>
              {t.label}
            </option>
          ))}
        </optgroup>
      ))}
    </select>
  );
}
