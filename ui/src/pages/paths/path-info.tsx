import type { Ref } from "react";
import { VerdictMark } from "../../components/verdict-mark";
import { VERDICT_DEFINITION, VERDICTS } from "../../lib/verdict";

const TERMS: [string, string][] = [
  ["Gate", "A rule set a connection passes, such as a NetworkPolicy or a Service."],
  ["Gate chain", "The gates between the two ends, in order. One that blocks is enough to deny the path."],
  [
    "Address range",
    "A part of a network endpoint that the ipBlock rules treat alike; a path can be open from one and closed from another.",
  ],
  ["Assumptions", "Cluster settings the verdict rests on."],
  ["Not examined", "Parts of the network Suiro did not check; they could still block an allowed path."],
];

/** The Info tab: what the words on this page mean. */
export function PathInfo({ heading }: { heading: Ref<HTMLHeadingElement> }) {
  return (
    <>
      <h2 ref={heading} tabIndex={-1} className="paths-heading">
        About paths
      </h2>
      <p>
        Paths shows what the rules allow between two endpoints, per destination port range. Suiro does not send traffic.
      </p>
      <dl className="paths-info-terms">
        {VERDICTS.map((v) => (
          <div key={v}>
            <dt>
              <VerdictMark verdict={v} />
            </dt>
            <dd className="ui-muted">{VERDICT_DEFINITION[v]}</dd>
          </div>
        ))}
        {TERMS.map(([term, text]) => (
          <div key={term}>
            <dt>{term}</dt>
            <dd>{text}</dd>
          </div>
        ))}
      </dl>
      <p className="ui-muted">Pick a source and destination to check one connection.</p>
    </>
  );
}
