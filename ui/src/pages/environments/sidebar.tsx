import { useSyncExternalStore, type ReactNode } from "react";
import { Logo } from "../../components/icons";
import { ModeToggle } from "../../components/mode-toggle";
import { SettingsLink } from "../../components/settings-link";
import { VersionLabel } from "../../components/version-label";

// Below 1200 px the brand column gives way to a slim row at the top of the main column (see environments.css).
const NARROW_QUERY = "(max-width: 1199.98px)";

function subscribeNarrow(onChange: () => void) {
  if (typeof window.matchMedia !== "function") return () => {};
  const query = window.matchMedia(NARROW_QUERY);
  query.addEventListener("change", onChange);
  return () => query.removeEventListener("change", onChange);
}

/** Whether the window is too narrow for the brand column; false where media queries are not available. */
function useNarrow(): boolean {
  return useSyncExternalStore(subscribeNarrow, () =>
    typeof window.matchMedia === "function" ? window.matchMedia(NARROW_QUERY).matches : false,
  );
}

function Meta({ className }: { className: string }) {
  return (
    <div className={`app-meta ${className}`}>
      <VersionLabel />
      <ModeToggle />
      <SettingsLink />
    </div>
  );
}

/** The brand column: logo, wordmark and tagline centred, the version and appearance buttons at its foot. */
export function Sidebar() {
  return (
    <div className="env-sidebar">
      <div className="env-brand">
        <Logo className="env-logo" size={200} />
        <div className="env-wordmark">
          <span className="env-wordmark-latin">suiro</span>
          <span className="env-wordmark-bar" aria-hidden="true">
            │
          </span>
          <span className="env-wordmark-jp" lang="ja">
            水路
          </span>
        </div>
        <p className="env-tagline">
          Shows whether a change breaks a network path that must work, or opens one that must stay closed, before it
          is merged.
        </p>
      </div>
      <Meta className="env-sidebar-footer" />
    </div>
  );
}

/** The slim row that replaces the brand column on narrow windows. */
export function BrandRow() {
  return (
    <div className="env-brandrow">
      <Logo size={24} />
      <span className="env-brandrow-wordmark">
        <span className="env-brandrow-latin">suiro</span>
        <span className="env-brandrow-bar" aria-hidden="true">
          │
        </span>
        <span className="env-brandrow-jp" lang="ja">
          水路
        </span>
      </span>
      <span className="env-spacer" />
      <Meta className="env-brandrow-meta" />
    </div>
  );
}

/**
 * The page frame shared by the Environments and Settings pages: the brand column from 1200 px up, below that the slim
 * brand row at the top of the main column.
 */
export function BrandFrame({ mainClassName, children }: { mainClassName: string; children: ReactNode }) {
  const narrow = useNarrow();
  return (
    <div className="env-page">
      <main className={mainClassName}>
        {narrow && <BrandRow />}
        {children}
      </main>
      {/* After the main column in tab order, drawn to its left (order: -1 in environments.css). */}
      {!narrow && <Sidebar />}
    </div>
  );
}
