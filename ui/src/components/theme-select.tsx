import { useEffect, useState } from "react";
import { THEMES, applyTheme, isThemeId, readTheme, subscribeTheme } from "../theme/theme";
import "./app-meta.css";

const GROUPS = [
  { label: "Light", dark: false },
  { label: "Dark", dark: true },
];

/** The theme menu: shows the current theme and switches the whole page on change. */
export function ThemeSelect() {
  const [theme, setTheme] = useState(readTheme);
  useEffect(() => {
    // The same as the early script in index.html, for a page loaded without it.
    document.documentElement.setAttribute("data-theme", theme);
    return subscribeTheme(setTheme);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- applied once at mount; later changes arrive through subscribeTheme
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
