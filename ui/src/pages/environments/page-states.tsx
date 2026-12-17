import type { CSSProperties } from "react";
import { Link, useSearchParams } from "react-router";
import { EmptyGlyph, PartialIcon } from "../../components/icons";
import "../../components/page.css";
import { focusOpener } from "../../registrations/opener";
import { registerSearch } from "../../registrations/panel-url";
import type { NoMatchReason } from "./model";

// Per-row placeholder widths of the frame's loading card (A2), one entry per skeleton row.
const SKELETON_WIDTHS = [
  { name: "56px", layers: "88px", status: "96px", line: "70%" },
  { name: "32px", layers: "88px", status: "110px", line: "64%" },
  { name: "64px", layers: "88px", status: "96px", line: "72%" },
  { name: "64px", layers: "120px", status: "120px", line: "60%" },
  { name: "56px", layers: "88px", status: "96px", line: "74%" },
  { name: "52px", layers: "88px", status: "104px", line: "58%" },
];

const width = (w: string) => ({ "--skel-w": w }) as CSSProperties;

/** The loading card body: six placeholder rows with nothing focusable. */
export function SkeletonRows() {
  return (
    <>
      {SKELETON_WIDTHS.map((w, i) => (
        <div className="env-skel-row" key={i} aria-hidden="true">
          <span className="ui-skel env-skel-name" style={width(w.name)} />
          <span className="ui-skel env-skel-layers" style={width(w.layers)} />
          <span className="ui-skel env-skel-status" style={width(w.status)} />
          <div className="env-skel-paths">
            <span className="ui-skel env-skel-bar" />
            <span className="ui-skel env-skel-line" style={width(w.line)} />
          </div>
          <span className="ui-skel env-skel-findings" />
          <span />
        </div>
      ))}
    </>
  );
}

/** The stale-data or unreachable note shown in the slot above the header. */
export function Strip(props: { message: string; onRetry: () => void }) {
  return (
    <div className="env-strip" role="status">
      <PartialIcon />
      <span>{props.message}</span>
      <span className="env-spacer" />
      <button type="button" className="env-retry" onClick={props.onRetry}>
        Retry
      </button>
    </div>
  );
}

/** The block shown when no environment exists and none is waiting; its actions need the permission to register. */
export function EmptyBlock(props: { canRegister: boolean }) {
  const [params] = useSearchParams();
  const register = { search: registerSearch(params, { step: "details" }) };
  return (
    <div className="env-empty">
      <EmptyGlyph />
      <h2>No environments yet</h2>
      {props.canRegister ? (
        <>
          <p>
            An environment appears here once it is declared in a registration file.
            <br />
            Registrations live in your platform repository and are added by pull request.
          </p>
          <div className="env-empty-actions">
            <Link className="env-empty-primary" to={register} data-register-opener="" onClick={focusOpener}>
              Register an application
            </Link>
            <Link className="env-empty-how" to={register} data-register-opener="" onClick={focusOpener}>
              How registration works
            </Link>
          </div>
        </>
      ) : (
        <p>Ask a Suiro admin to register an application.</p>
      )}
    </div>
  );
}

/**
 * The card body when the first load failed: the strip above says why, this says what happens next. `answered`:
 * the server replied, with an error.
 */
export function UnavailableBlock({ answered }: { answered: boolean }) {
  return (
    <div className="env-block">
      <p className="env-block-title">The environment list could not be loaded.</p>
      <p className="env-block-note">
        {answered ? "The server answered with an error. Trying again every few seconds." : "It loads once the server answers."}
      </p>
    </div>
  );
}

const FILTER_EMPTY_TEXT = {
  attention: "No environments need attention.",
  failed: "No failed environments.",
  waiting: "No registrations waiting.",
} as const;

/** The card body when the search or the filter hides every row; it always offers a way back. */
export function NoMatchBlock(props: { reason: NoMatchReason; onClearSearch: () => void; onShowAll: () => void }) {
  const { reason } = props;
  const showAll = (
    <button type="button" onClick={props.onShowAll}>
      Show all
    </button>
  );
  if (reason.kind === "search") {
    return (
      <div className="env-block">
        <p className="env-block-title">{`No environment matches “${reason.query}”.`}</p>
        <p className="env-block-note">Search looks at environment names.</p>
        <div className="env-block-actions">
          <button type="button" onClick={props.onClearSearch}>
            Clear search
          </button>
          {reason.filter !== "all" && showAll}
        </div>
      </div>
    );
  }
  return (
    <div className="env-block">
      <p className="env-block-title">{FILTER_EMPTY_TEXT[reason.filter]}</p>
      <div className="env-block-actions">{showAll}</div>
    </div>
  );
}
