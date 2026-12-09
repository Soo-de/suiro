import { EmptyGlyph, WarnIcon } from "./icons";
import type { Filter } from "./model";

const SKELETON_ROWS = 6;

/** The loading card body: six placeholder rows with nothing focusable. */
export function SkeletonRows() {
  return (
    <>
      {Array.from({ length: SKELETON_ROWS }, (_, i) => (
        <div className="env-skel-row" key={i} aria-hidden="true">
          <span className="env-skel env-skel-name" />
          <span className="env-skel env-skel-layers" />
          <span className="env-skel env-skel-status" />
          <div className="env-skel-paths">
            <span className="env-skel env-skel-bar" />
            <span className="env-skel env-skel-line" />
          </div>
          <span className="env-skel env-skel-findings" />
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
      <WarnIcon />
      <span>{props.message}</span>
      <span className="env-spacer" />
      <button type="button" className="env-retry" onClick={props.onRetry}>
        Retry
      </button>
    </div>
  );
}

/** The block shown when no environment exists and none is waiting; it has no actions until registration exists. */
export function EmptyBlock(props: { canRegister: boolean }) {
  return (
    <div className="env-empty">
      <EmptyGlyph />
      <h2>No environments yet</h2>
      {props.canRegister ? (
        <>
          <p>An environment appears here once it is declared in a registration file.</p>
          <p>Registrations live in your platform repository and are added by pull request.</p>
        </>
      ) : (
        <p>Ask a Suiro admin to register an application.</p>
      )}
    </div>
  );
}

const FILTER_EMPTY_TEXT = {
  attention: "No environments need attention.",
  failed: "No failed environments.",
  waiting: "No registrations waiting.",
} as const;

/** The card body when the search or the filter hides every row; it always offers a way back. */
export function NoMatchBlock(props: {
  query: string;
  filter: Filter;
  onClearSearch: () => void;
  onShowAll: () => void;
}) {
  const query = props.query.trim();
  const showAll = (
    <button type="button" onClick={props.onShowAll}>
      Show all
    </button>
  );
  if (query !== "") {
    return (
      <div className="env-block">
        <p className="env-block-title">{`No environment matches “${query}”.`}</p>
        <p className="env-block-note">Search looks at environment names.</p>
        <div className="env-block-actions">
          <button type="button" onClick={props.onClearSearch}>
            Clear search
          </button>
          {props.filter !== "all" && showAll}
        </div>
      </div>
    );
  }
  return (
    <div className="env-block">
      <p className="env-block-title">{props.filter === "all" ? "" : FILTER_EMPTY_TEXT[props.filter]}</p>
      <div className="env-block-actions">{showAll}</div>
    </div>
  );
}
