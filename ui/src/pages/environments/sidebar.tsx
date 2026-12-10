import { Logo } from "../../components/icons";
import { ModeToggle } from "../../components/mode-toggle";
import { SettingsLink } from "../../components/settings-link";
import { VersionLabel } from "../../components/version-label";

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
