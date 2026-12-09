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
