import { Link } from "react-router";
import { GearIcon } from "./icons";
import "./app-meta.css";

/** The gear that opens the settings page. */
export function SettingsLink() {
  return (
    <Link className="app-icon-button" to="/settings" aria-label="Settings" title="Settings">
      <GearIcon />
    </Link>
  );
}
