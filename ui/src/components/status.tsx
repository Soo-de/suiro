import { formatCount, type Counts, type LayersCell, type StatusKind } from "../lib/status";
import { formatFullTime, formatWhen } from "../lib/time";
import { GateGlyph, StatusIcon } from "./icons";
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

const VERDICTS: (keyof Counts)[] = ["allow", "deny", "placement", "unknown"];

/** Legend widths are bucketed by text length so the row's container query can pick full or compact form. */
const FIT_STEP = 4;
const FIT_MIN = 32;
const FIT_MAX = 56;

function fitBucket(texts: string[]): number {
  const length = texts.reduce((n, t) => n + t.length, 0);
  const bucket = Math.ceil(length / FIT_STEP) * FIT_STEP;
  return Math.min(Math.max(bucket, FIT_MIN), FIT_MAX);
}

/**
 * The paths per verdict as a bar with a legend; the bar's label carries the numbers for screen readers.
 * In a row the legend drops its words when the cell is too narrow (see status.css).
 */
export function PathsBar({ counts, size }: { counts: Counts; size: "row" | "page" }) {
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
      <div className="ui-legend" aria-hidden="true">
        {VERDICTS.map((v, i) => (
          <span key={v}>
            <i className={`ui-seg-${v}`} />
            <span className="ui-legend-text" data-count={formatCount(counts[v])}>
              {texts[i]}
            </span>
          </span>
        ))}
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
