import { Link, useSearchParams } from "react-router";
import { usePermissions } from "../../app/permissions";
import { ChevronIcon } from "../../components/icons";
import "../../components/page.css";
import { focusOpener } from "../../registrations/opener";
import { registerSearch } from "../../registrations/panel-url";
import { environmentPath } from "../../shell/navigation";
import { formatCount } from "../../lib/status";
import { LayersView, PathsBar, StatusLine } from "../../components/status";
import { isWaiting, type FindingsCell, type PathsCell, type Row } from "./model";


function LastAnalysis({ row, now }: { row: Row; now: Date }) {
  if (row.couldNotLoad) return <span className="env-note">Could not load</span>;
  return <StatusLine kind={row.kind} label={row.label} time={row.time} now={now} wrap={isWaiting(row)} />;
}

function Paths({ cell }: { cell: PathsCell }) {
  switch (cell.kind) {
    case "skeleton":
      return (
        <div className="env-skel-paths" aria-hidden="true">
          <span className="ui-skel env-skel-bar" />
          <span className="ui-skel env-skel-line" />
        </div>
      );
    case "dash":
      return <span className="env-muted">—</span>;
    case "text":
      return (
        <div className={cell.strong ? "env-note env-hint" : "env-muted"} title={cell.text}>
          {cell.text}
        </div>
      );
    case "bar":
      return <PathsBar counts={cell.counts} size="row" />;
  }
}

function Findings({ cell, onDismiss }: { cell: FindingsCell; onDismiss: () => void }) {
  switch (cell.kind) {
    case "skeleton":
      return <span className="ui-skel env-skel-findings" aria-hidden="true" />;
    case "empty":
      return <span />;
    case "dismiss":
      return (
        <button type="button" className="env-dismiss" onClick={onDismiss}>
          Dismiss
        </button>
      );
    case "text":
      return (
        <span className="env-muted" title={cell.text}>
          {cell.text}
        </span>
      );
    case "count":
      if (cell.count === 0) return <span className="env-muted">No open findings</span>;
      return (
        <span>
          <span className="env-findings-count">{formatCount(cell.count)}</span>
          {cell.count === 1 ? " finding" : " findings"}
        </span>
      );
  }
}

/** One environment in the list. A Waiting row is a plain block; its name links to the registration's status. */
export function EnvironmentRow(props: { row: Row; now: Date; onDismiss: (name: string) => void }) {
  const { row, now } = props;
  const waiting = isWaiting(row);
  const { canRegister } = usePermissions();
  const [params] = useSearchParams();
  const statusLink = waiting && canRegister;
  const content = (
    <>
      {statusLink ? (
        <Link
          className="env-name env-name-link"
          title={row.name}
          to={{ search: registerSearch(params, { step: "status", environment: row.name }) }}
          onClick={focusOpener}
        >
          {row.name}
        </Link>
      ) : (
        <span className="env-name" title={row.name}>
          {row.name}
        </span>
      )}
      <LayersView cell={row.layers} />
      <LastAnalysis row={row} now={now} />
      <Paths cell={row.paths} />
      <Findings cell={row.findings} onDismiss={() => props.onDismiss(row.name)} />
      {waiting && !statusLink ? <span /> : <ChevronIcon />}
    </>
  );
  return (
    <li className="env-item" data-row={row.name}>
      {waiting ? (
        <div className="env-row env-row-waiting">{content}</div>
      ) : (
        <Link className="env-row env-row-link" to={environmentPath(row.name)}>
          {content}
        </Link>
      )}
    </li>
  );
}
