import { WarnIcon } from "./icons";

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
