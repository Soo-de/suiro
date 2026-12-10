import "./app-meta.css";

// A numeric version reads as "v0.1.0"; a commit hash or "dev" is shown as is.
const VERSION = /^\d/.test(__SUIRO_VERSION__) ? `v${__SUIRO_VERSION__}` : __SUIRO_VERSION__;

/** The version this build was made from, the same string the server binary carries. */
export function VersionLabel() {
  return <span className="app-version">{VERSION}</span>;
}
