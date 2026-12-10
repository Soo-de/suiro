import { MoonIcon, SunIcon } from "./icons";
import { isDark, toggleMode, useAppearance } from "../theme/theme";
import "./app-meta.css";

/** Flips the page between its theme family's light and dark; shows a sun in light and a moon in dark. */
export function ModeToggle() {
  const { appearance } = useAppearance();
  const dark = isDark(appearance);
  const label = dark ? "Switch to light mode" : "Switch to dark mode";
  return (
    <button type="button" className="app-icon-button" aria-label={label} title={label} onClick={toggleMode}>
      {dark ? <MoonIcon /> : <SunIcon />}
    </button>
  );
}
