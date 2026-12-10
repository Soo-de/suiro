import { useId } from "react";
import { Link } from "react-router";
import { FAMILIES, setAppearance, useAppearance, type BaseThemeId, type Mode } from "../../theme/theme";
import { BrandFrame } from "../environments/sidebar";
import "../environments/environments.css";
import "./settings.css";

const MODE_LABELS: { id: Mode; label: string }[] = [
  { id: "light", label: "Light" },
  { id: "dark", label: "Dark" },
  { id: "system", label: "System" },
];

// Drawn inside its own data-theme scope, so the colors are that theme's tokens, not the page's.
function Swatch({ theme }: { theme: BaseThemeId }) {
  return (
    <span className="settings-swatch" data-theme={theme} aria-hidden="true">
      <span className="settings-swatch-bar" />
      <span className="settings-swatch-text" />
      <span className="settings-swatch-accent" />
    </span>
  );
}

/** The appearance settings: theme family, mode and color-blind statuses, each applied and stored at once. */
export function SettingsPage() {
  const { appearance } = useAppearance();
  const helpId = useId();
  return (
    <BrandFrame mainClassName="settings-main">
      <div className="settings-head">
        <Link className="settings-back" to="/environments">
          All environments
        </Link>
        <h1>Settings</h1>
      </div>
      <section className="settings-section" aria-labelledby="settings-appearance">
        <h2 id="settings-appearance">Appearance</h2>

        <fieldset className="settings-field">
          <legend>Theme</legend>
          <div className="settings-cards">
            {FAMILIES.map((f) => (
              <label key={f.id} className="settings-card">
                <input
                  type="radio"
                  name="settings-family"
                  value={f.id}
                  checked={appearance.family === f.id}
                  onChange={() => setAppearance({ ...appearance, family: f.id })}
                />
                <span className="settings-swatches">
                  <Swatch theme={f.light} />
                  <Swatch theme={f.dark} />
                </span>
                <span className="settings-card-name">{f.label}</span>
                <span className="settings-card-character">{f.character}</span>
              </label>
            ))}
          </div>
        </fieldset>

        <fieldset className="settings-field">
          <legend>Mode</legend>
          <div className="settings-segments">
            {MODE_LABELS.map((m) => (
              <label key={m.id} className="settings-segment">
                <input
                  type="radio"
                  name="settings-mode"
                  value={m.id}
                  checked={appearance.mode === m.id}
                  onChange={() => setAppearance({ ...appearance, mode: m.id })}
                />
                <span>{m.label}</span>
              </label>
            ))}
          </div>
        </fieldset>

        <div className="settings-field">
          <label className="settings-switch">
            <input
              type="checkbox"
              role="switch"
              checked={appearance.colorBlind}
              aria-describedby={helpId}
              onChange={(e) => setAppearance({ ...appearance, colorBlind: e.target.checked })}
            />
            <span className="settings-switch-track" aria-hidden="true" />
            <span>Color-blind statuses</span>
          </label>
          <p id={helpId} className="settings-help">
            Statuses use the Okabe-Ito colors; shapes and labels stay.
          </p>
        </div>
      </section>
    </BrandFrame>
  );
}
