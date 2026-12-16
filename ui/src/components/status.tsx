import { Link, type To } from "react-router";
import type { Verdict } from "../api/types";
import { formatCount, type Counts, type LayersCell, type StatusKind } from "../lib/status";
import { formatFullTime, formatWhen } from "../lib/time";
import { VERDICTS } from "../lib/verdict";
import { CheckIcon, GateGlyph, StatusIcon } from "./icons";
import "./status.css";

function LayersDash({ label }: { label: string }) {
  return (
    <span className="ui-status-muted" role="img" aria-label={label}>
      —
    </span>
  );
}

/** The layer chips of an analysis, or what stands in for them while there are none. */
export function LayersView({ cell }: { cell: LayersCell }) {
  switch (cell.kind) {
    case "skeleton":
      return <span className="ui-chips-skel" aria-hidden="true" />;
    case "none-yet":
      return <LayersDash label="No layers yet" />;
    case "unknown":
      return <LayersDash label="Layers not known" />;
    case "known":
      return (
        <div
          className="ui-chips"
          role="img"
          aria-label={`Layers: ${[cell.kubernetes && "Kubernetes", cell.aws && "AWS"].filter(Boolean).join(", ")}`}
        >
          {cell.kubernetes && <span>Kubernetes</span>}
          {cell.kubernetes && cell.aws && <GateGlyph />}
          {cell.aws && <span>AWS</span>}
        </div>
      );
  }
}

/** Legend widths are bucketed by text length so the row's container query can pick full or compact form. */
const FIT_STEP = 4;
const FIT_MIN = 32;
const FIT_MAX = 56;

function fitBucket(texts: string[]): number {
  const length = texts.reduce((n, t) => n + t.length, 0);
  const bucket = Math.ceil(length / FIT_STEP) * FIT_STEP;
  return Math.min(Math.max(bucket, FIT_MIN), FIT_MAX);
}

type Legend = { to: (v: Verdict) => To | undefined; selected?: ReadonlySet<Verdict> | undefined };

type PathsBarProps = { counts: Counts } & ({ size: "row" } | { size: "page"; legend?: Legend | undefined });

/**
 * The paths per verdict as a bar with a legend; the bar's label carries the numbers for screen readers.
 * In a row the legend drops its words when the cell is too narrow (see status.css). With `legend` the items
 * that have a target are links, and the legend is no longer hidden from screen readers.
 */
export function PathsBar(props: PathsBarProps) {
  const { counts, size } = props;
  const legend = props.size === "page" ? props.legend : undefined;
  const texts = VERDICTS.map((v) => `${formatCount(counts[v])} ${v}`);
  const label = `Paths: ${texts.join(", ")}`;
  const row = size === "row";
  return (
    <div
      className={row ? "ui-paths-row" : "ui-paths-page"}
      title={row ? label : undefined}
      data-fit={row ? fitBucket(texts) : undefined}
    >
      <div className="ui-bar" role="img" aria-label={label}>
        {VERDICTS.filter((v) => counts[v] > 0).map((v) => (
          <i key={v} className={`ui-seg-${v}`} style={{ flex: `${counts[v]} 0 0` }} />
        ))}
      </div>
      <div className="ui-legend" aria-hidden={legend ? undefined : true}>
        {VERDICTS.map((v, i) => {
          const to = legend?.to(v);
          const selected = legend?.selected?.has(v);
          const item = (
            <>
              <i className={`ui-seg-${v}`} />
              {selected && <CheckIcon />}
              <span className="ui-legend-text" data-count={formatCount(counts[v])}>
                {texts[i]}
              </span>
            </>
          );
          return to === undefined ? (
            <span key={v}>{item}</span>
          ) : (
            <Link key={v} to={to} aria-current={selected ? "true" : undefined}>
              {item}
            </Link>
          );
        })}
      </div>
    </div>
  );
}

/** A status icon with its label and, if given, its time; `wrap` lets a long label take several lines. */
export function StatusLine(props: {
  kind: StatusKind | "waiting";
  label: string;
  time?: string;
  now: Date;
  wrap?: boolean;
}) {
  const { kind, label, time, now, wrap } = props;
  const labelClass =
    kind === "partial" || kind === "failed-first" || kind === "failed-older"
      ? "ui-label-strong"
      : kind === "reading"
        ? "ui-label-reading"
        : "ui-label";
  return (
    <div className={`ui-status${wrap ? " ui-status-wrap" : ""}`}>
      <StatusIcon kind={kind} />
      <span className={labelClass} title={label}>
        {label}
      </span>
      {time && (
        <time className="ui-status-muted" dateTime={time} title={formatFullTime(time)}>
          {`· ${formatWhen(time, now)}`}
        </time>
      )}
    </div>
  );
}
