import "./app-meta.css";

const BUILD_VERSION = String(import.meta.env.SUIRO_VERSION);
// A numeric version reads as "v0.1.0"; anything else (such as "dev") is shown as is.
const VERSION = /^\d/.test(BUILD_VERSION) ? `v${BUILD_VERSION}` : BUILD_VERSION;

/** The version this build was made from, the same string the server binary carries. */
export function VersionLabel() {
  return <span className="app-version">{VERSION}</span>;
}
