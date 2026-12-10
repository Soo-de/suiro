import type { ReactNode } from "react";
import type { Environment } from "../../api/types";
import { LayersView, StatusLine } from "../../components/status";
import { classify, statusLabel, statusTime, type LayersCell } from "../../lib/status";
import { formatWhen } from "../../lib/time";

/** What the card knows: nothing yet, a list that failed to load, or the environment's entry. */
export type HeaderState = { kind: "loading" } | { kind: "not-loaded" } | { kind: "listed"; env: Environment };

function Cell({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="ov-cell">
      <span className="ov-lb">{label}</span>
      {children}
    </div>
  );
}

function Analysis({ env, now }: { env: Environment; now: Date }) {
  const c = classify(env);
  const time = statusTime(c);
  return (
    <>
      <StatusLine kind={c.kind} label={statusLabel(c)} {...(time ? { time } : {})} now={now} wrap />
      {c.kind === "failed-older" && (
        <span className="ov-lb">{`Result is from ${formatWhen(c.baseline.createdAt, now)}`}</span>
      )}
    </>
  );
}

export function HeaderCard(props: { name: string; state: HeaderState; layers: LayersCell; now: Date }) {
  const { name, state, layers, now } = props;
  return (
    <div className="ov-card ov-header">
      <Cell label="Environment">
        <span className="ov-name">{name}</span>
      </Cell>
      <Cell label="Layers">
        <LayersView cell={layers} />
      </Cell>
      <Cell label="Analysis">
        {state.kind === "loading" ? (
          <span className="ov-skel ov-skel-status" aria-hidden="true" />
        ) : state.kind === "not-loaded" ? (
          <span className="ov-muted">Not loaded</span>
        ) : (
          <Analysis env={state.env} now={now} />
        )}
      </Cell>
    </div>
  );
}
