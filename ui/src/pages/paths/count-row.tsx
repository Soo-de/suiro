import type { Ref } from "react";
import type { To } from "react-router";
import type { Verdict } from "../../api/types";
import { PathsBar } from "../../components/status";
import { countLine } from "../../lib/path-counts";
import type { PathFilter } from "../../lib/path-filter";
import type { Counts } from "../../lib/status";
import { VERDICTS } from "../../lib/verdict";

/** How many paths there are; with exact counts also the bar, whose legend toggles the verdict filter. */
export function CountRow(props: {
  exact: Counts | undefined;
  verdicts: readonly Verdict[];
  loaded: number;
  more: boolean;
  to: (changes: Partial<PathFilter>) => To;
  lineRef: Ref<HTMLParagraphElement>;
}) {
  const { exact, verdicts, loaded, more, to, lineRef } = props;
  const toggled = (v: Verdict) => VERDICTS.filter((other) => verdicts.includes(other) !== (other === v));
  return (
    <div className="paths-count">
      {/* Focusable by script: it takes the focus when "Load more" goes away. */}
      <p ref={lineRef} tabIndex={-1}>
        {countLine(exact, verdicts, loaded, more)}
      </p>
      {exact && (
        <PathsBar
          counts={exact}
          size="page"
          legend={{ to: (v) => to({ verdict: toggled(v) }), selected: new Set(verdicts) }}
        />
      )}
    </div>
  );
}
