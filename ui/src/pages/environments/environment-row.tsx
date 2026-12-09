import { Link } from "react-router";
import { formatFullTime, formatWhen } from "../../lib/time";
import { ChevronIcon, DashedIcon, DoneIcon, FailedIcon, PartialIcon } from "./icons";
import type { Row } from "./model";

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

/** One environment in the list. A Waiting row is a plain block: it has no link until the register panel exists. */
export function EnvironmentRow(props: { row: Row; now: Date; onDismiss: (name: string) => void }) {
  const { row, now } = props;
  const content = (
    <>
      <span className="env-name" title={row.name}>
        {row.name}
      </span>
      <span />
      <LastAnalysis row={row} now={now} />
      <span />
      <span />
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
