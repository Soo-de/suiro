import { isVerdict, VERDICT_DEFINITION, VERDICT_LABEL } from "../lib/verdict";
import { VerdictIcon } from "./icons";
import "./status.css";

/** A verdict as icon and word; a value this UI does not know is shown as it is. */
export function VerdictMark({ verdict }: { verdict: string }) {
  const known = isVerdict(verdict) ? verdict : undefined;
  const label = known ? VERDICT_LABEL[known] : verdict;
  return (
    // Named, so the title stays a description and never replaces the word.
    <span className="ui-verdict" role="img" aria-label={label} title={known ? VERDICT_DEFINITION[known] : verdict}>
      <VerdictIcon verdict={known ?? "unknown"} />
      <span>{label}</span>
    </span>
  );
}
