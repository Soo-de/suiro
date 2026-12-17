import { useId, useState } from "react";
import type { AnalysisSummary, PathDetail, RegisteredSource } from "../../api/types";
import { GateMark } from "../../components/icons";
import { reasonLabel } from "../../lib/reasons";
import { chainNote, firstPair, gateName, outcomeWord, pairLabel, stepView, type Ends, type StepLine } from "./chain";
import { Fold } from "./fold";
import { Place } from "./place";

const MAX_LINES = 5;

type Common = { summary: AnalysisSummary; sources: readonly RegisteredSource[] | undefined };

function Line({ line, summary, sources }: { line: StepLine } & Common) {
  const { name, kind } = gateName(line.gate);
  return (
    <div className="paths-step-line">
      <span className="paths-mono">{name}</span>
      {kind && <span className="ui-muted">{` ${kind}`}</span>}
      {line.text && <span className="ui-muted">{` ${line.text}`}</span>}
      <Place origin={line.origin} summary={summary} sources={sources} />
    </div>
  );
}

/**
 * The chain of one class pair: the gates between the two ends in path order. With several pairs (address ranges
 * of an ipBlock split) a radio picks the pair shown, starting on the one that explains the verdict.
 */
export function GateChain(props: {
  detail: PathDetail;
  ends: Ends;
  split: "source" | "destination" | undefined;
  /** Reason codes the Reasons section above already explains. */
  explained: ReadonlySet<string>;
} & Common) {
  const { detail, ends, split, explained, summary, sources } = props;
  const group = useId();
  const [chosen, setChosen] = useState(() => firstPair(detail));
  const result = detail.classes[Math.min(chosen, detail.classes.length - 1)];
  if (!result) return null;
  const note = chainNote(result);
  const enforcement = summary.profile.networkPolicyEnforcement;
  // Unsplit ends stay out: one unlabelled list of both would read as one end's.
  const addresses = split ? result.pair[split].addresses : [];

  return (
    <div className="paths-chain">
      {detail.classes.length > 1 && (
        <fieldset className="paths-pairs">
          <legend>Address ranges</legend>
          {split && <p className="ui-muted">{`${ends[split]} is split by the ipBlock rules that apply to it.`}</p>}
          <div className="paths-pair-list">
            {detail.classes.map((c, i) => (
              <label key={i} className="paths-pair">
                <input type="radio" name={group} checked={i === chosen} onChange={() => setChosen(i)} />
                <span className="paths-mono">{pairLabel(c.pair, split)}</span>
                <GateMark outcome={c.outcome} />
                <span className="ui-muted">{outcomeWord(c.outcome)}</span>
              </label>
            ))}
          </div>
        </fieldset>
      )}
      {addresses.length > 1 && (
        <details>
          <summary>All addresses</summary>
          <ul className="ui-list paths-mono">
            {addresses.map((a) => (
              <li key={a}>{a}</li>
            ))}
          </ul>
        </details>
      )}
      {note && <p className="ui-muted">{note}</p>}
      <ol className="paths-steps">
        <li className="paths-end">{ends.source}</li>
        {result.gates.map((step, i) => {
          const view = stepView(step, result.outcome, { detail, ends, enforcement });
          const muted = view.outcome === "pass" && !view.deciding;
          const reason = view.reason ? reasonLabel(view.reason) : undefined;
          return (
            <li key={i} className={muted ? "paths-step paths-step-muted" : "paths-step"}>
              <GateMark outcome={view.outcome} />
              <div className="paths-step-body">
                <div className="paths-step-head">
                  <strong>{view.title}</strong>
                  <span className="ui-muted">{outcomeWord(view.outcome)}</span>
                </div>
                {reason && view.reason && (
                  <p>
                    {reason.label}
                    {!explained.has(view.reason) && reason.title && <span className="ui-muted">{` · ${reason.title}`}</span>}
                  </p>
                )}
                {view.text && <p className={view.lines.length === 0 ? undefined : "ui-muted"}>{view.text}</p>}
                {view.lines.length > 0 && (
                  <div className="paths-step-lines">
                    <Fold max={MAX_LINES}>
                      {view.lines.map((line, n) => (
                        <Line key={n} line={line} summary={summary} sources={sources} />
                      ))}
                    </Fold>
                  </div>
                )}
              </div>
            </li>
          );
        })}
        <li className="paths-end">{ends.destination}</li>
      </ol>
    </div>
  );
}
