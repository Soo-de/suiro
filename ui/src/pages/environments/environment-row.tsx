import { Link } from "react-router";
import { formatFullTime, formatWhen } from "../../lib/time";
import { ChevronIcon, DashedIcon, DoneIcon, FailedIcon, GateGlyph, PartialIcon } from "./icons";
import { type Counts, type FindingsCell, type LayersCell, type PathsCell, type Row } from "./model";

const num = (n: number) => n.toLocaleString("en-US");

function StatusIcon({ row }: { row: Row }) {
  switch (row.kind) {
    case "done":
      return <DoneIcon />;
    case "partial":
      return <PartialIcon />;
    case "failed-first":
    case "failed-older":
      return <FailedIcon />;
    default:
      return <DashedIcon className={row.waiting ? "env-icon-top" : ""} />;
  }
}

function LastAnalysis({ row, now }: { row: Row; now: Date }) {
  if (row.couldNotLoad) return <span className="env-could-not">Could not load</span>;
  const labelClass =
    row.kind === "partial" || row.kind === "failed-first" || row.kind === "failed-older"
      ? "env-label-strong"
      : row.kind === "reading"
        ? "env-label-reading"
        : "env-label";
  return (
    <div className={`env-status${row.waiting ? " env-status-wrap" : ""}`}>
      <StatusIcon row={row} />
      <span className={labelClass}>{row.label}</span>
      {row.time && (
        <time className="env-muted" dateTime={row.time} title={formatFullTime(row.time)}>
          {`· ${formatWhen(row.time, now)}`}
        </time>
      )}
    </div>
  );
}

function Layers({ cell }: { cell: LayersCell }) {
  switch (cell.kind) {
    case "skeleton":
      return <span className="env-skel env-skel-layers" aria-hidden="true" />;
    case "none-yet":
      return (
        <span className={"env-muted"} role="img" aria-label="No layers yet">
          —
        </span>
      );
    case "unknown":
      return (
        <span className="env-muted" role="img" aria-label="Layers not known">
          —
        </span>
      );
    case "known":
      return (
        <div
          className="env-chips"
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

const VERDICTS: { key: keyof Counts; token: string }[] = [
  { key: "allow", token: "allow" },
  { key: "deny", token: "deny" },
  { key: "placement", token: "placement" },
  { key: "unknown", token: "unknown" },
];

function Bar({ counts }: { counts: Counts }) {
  const label = `Paths: ${VERDICTS.map((v) => `${num(counts[v.key])} ${v.key}`).join(", ")}`;
  return (
    <div>
      <div className="env-bar" role="img" aria-label={label}>
        {VERDICTS.filter((v) => counts[v.key] > 0).map((v) => (
          <i key={v.key} className={`env-seg env-seg-${v.token}`} style={{ flex: `${counts[v.key]} 0 0` }} />
        ))}
      </div>
      <div className="env-legend" aria-hidden="true">
        {VERDICTS.map((v) => (
          <span key={v.key}>
            <i className={`env-seg-${v.token}`} />
            {`${num(counts[v.key])} ${v.key}`}
          </span>
        ))}
      </div>
    </div>
  );
}

function Paths({ cell }: { cell: PathsCell }) {
  switch (cell.kind) {
    case "skeleton":
      return (
        <div className="env-skel-paths" aria-hidden="true">
          <span className="env-skel env-skel-bar" />
          <span className="env-skel env-skel-line" />
        </div>
      );
    case "dash":
      return <span className="env-muted">—</span>;
    case "text":
      return <div className={cell.strong ? "env-hint" : "env-muted"}>{cell.text}</div>;
    case "bar":
      return <Bar counts={cell.counts} />;
  }
}

function Findings({ cell, onDismiss }: { cell: FindingsCell; onDismiss: () => void }) {
  switch (cell.kind) {
    case "skeleton":
      return <span className="env-skel env-skel-findings" aria-hidden="true" />;
    case "empty":
      return <span />;
    case "dismiss":
      return (
        <button type="button" className="env-dismiss" onClick={onDismiss}>
          Dismiss
        </button>
      );
    case "text":
      return <span className="env-muted">{cell.text}</span>;
    case "count":
      if (cell.count === 0) return <span className="env-muted">No open findings</span>;
      return (
        <span>
          <span className="env-findings-count">{num(cell.count)}</span>
          {cell.count === 1 ? " finding" : " findings"}
        </span>
      );
  }
}

/** One environment in the list. A Waiting row is a plain block: it has no link until the register panel exists. */
export function EnvironmentRow(props: { row: Row; now: Date; onDismiss: (name: string) => void }) {
  const { row, now } = props;
  const content = (
    <>
      <span className="env-name" title={row.name}>
        {row.name}
      </span>
      <Layers cell={row.layers} />
      <LastAnalysis row={row} now={now} />
      <Paths cell={row.paths} />
      <Findings cell={row.findings} onDismiss={() => props.onDismiss(row.name)} />
      {row.waiting ? <span /> : <ChevronIcon />}
    </>
  );
  return (
    <li className="env-item" data-row={row.name}>
      {row.waiting ? (
        <div className="env-row env-row-waiting">{content}</div>
      ) : (
        <Link className="env-row env-row-link" to={`/e/${encodeURIComponent(row.name)}`}>
          {content}
        </Link>
      )}
    </li>
  );
}
