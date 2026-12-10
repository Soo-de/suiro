import { Logo } from "../../components/icons";

/** The brand column: logo, wordmark and tagline. It carries no version: nothing readable gives one. */
export function Sidebar() {
  return (
    <>
      <Logo className="env-logo" size={200} />
      <div className="env-sidebar">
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
    </>
  );
}
