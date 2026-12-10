import { useState } from "react";
import { describeError } from "../api/errors";
import { DashedIcon, FailedIcon, PartialIcon } from "../components/icons";
import { formatWhen } from "../lib/time";
import { SuccessIcon } from "./icons";
import type { PanelState, UpdatePanelState } from "./panel-state";
import { removePendingRegistrations, usePendingRegistrations } from "./pending";
import { entryValues, followOf } from "./pending-entry";
import { ProgressSteps } from "./progress";
import type { SourceRow } from "./progress-model";
import { useRegistrationProgress } from "./use-progress";
import { normalize } from "./values";

const NEXT_STEP = {
  "access-error": "Check that Suiro's GitHub App is installed on this repository.",
  "read-error": "Check the branch or tag; the server log has details.",
};

const readLine = (row: SourceRow, now: Date) =>
  [row.revision && `commit ${row.revision.slice(0, 7)}`, row.readAt && formatWhen(row.readAt, now)].filter(Boolean);

const isError = (row: SourceRow): row is SourceRow & { status: "access-error" | "read-error" } =>
  row.status === "access-error" || row.status === "read-error";

function SourceStatus({ row, now }: { row: SourceRow; now: Date }) {
  switch (row.status) {
    case "access-error":
    case "read-error":
      return (
        <div className="reg-source-status">
          <FailedIcon />
          <span>{row.status === "access-error" ? "Access error" : "Read error"}</span>
        </div>
      );
    case "read": {
      const details = readLine(row, now);
      return (
        <div className="reg-source-status">
          <SuccessIcon />
          <span className="reg-strong">Read</span>{" "}
          {details.length > 0 && <span className="reg-muted">{`· ${details.join(" · ")}`}</span>}
        </div>
      );
    }
    case "connecting":
      return (
        <div className="reg-source-status">
          <DashedIcon />
          <span>Connecting</span>
        </div>
      );
    default:
      return (
        <div className="reg-source-status reg-muted">
          {row.status === "not-listed" ? "Not read yet" : "Status not available"}
        </div>
      );
  }
}

function SourceCard({ row, now }: { row: SourceRow; now: Date }) {
  const last = isError(row) ? readLine(row, now) : [];
  return (
    <li className="reg-source">
      <div className="reg-source-head">
        <span className="reg-source-name">{row.id}</span>
        <SourceStatus row={row} now={now} />
      </div>
      <div className="reg-mono reg-muted">{`${row.repoURL} · ${row.path || "."} · ${row.targetRevision}`}</div>
      {isError(row) && (
        <>
          {row.message && <p>{row.message}</p>}
          <p>{NEXT_STEP[row.status]}</p>
          {last.length > 0 && <p className="reg-muted">{["Last read", ...last].join(" · ")}</p>}
        </>
      )}
    </li>
  );
}

export function StatusStep(props: {
  environment: string;
  state: PanelState;
  update: UpdatePanelState;
  onClose: () => void;
  onOpen: () => void;
}) {
  const { environment, state } = props;
  // The entry is dropped once the environment is listed; what it said is still what is followed.
  const found = usePendingRegistrations().find((p) => p.environment === environment);
  const [entry, setEntry] = useState(found);
  if (found && found !== entry) setEntry(found);

  const session = normalize(state.values);
  const own = session.environment === environment && session.team !== "" && session.name !== "";
  const entered = entry && entryValues(entry);
  const values = entered ?? (own ? state.values : undefined);
  const since = entry?.createdAt ?? (own ? state.addedAt : undefined);

  const progress = useRegistrationProgress({
    environment,
    ...(values && { follow: followOf(values) }),
    ...(since !== undefined && { since }),
  });
  // "Open environment" follows the environment list alone, whatever the sources answer.
  const { finished, late, listError, applications, listed, now, stale } = progress;
  const isNew = values ? values.environmentMode === "new" : !listed;

  function dismiss() {
    removePendingRegistrations([environment]);
    props.update((s) => {
      const next = { ...s };
      delete next.addedAt;
      return next;
    });
    props.onClose();
  }

  return (
    <>
      <div className="reg-body">
        {listError && (
          <div className="reg-note reg-note-warning" role="status">
            <PartialIcon />
            <span className="reg-note-text">{`${describeError(listError)}${stale ? " The progress may be out of date." : ""}`}</span>
          </div>
        )}
        {finished ? (
          <div className="reg-card">
            <SuccessIcon colored />
            <div>
              <h3>Registered</h3>
              <p className="reg-muted">
                {applications === undefined
                  ? environment
                  : `${environment} · ${applications} ${applications === 1 ? "application" : "applications"}`}
              </p>
            </div>
          </div>
        ) : (
          <div>
            <div className="reg-caption">Environment</div>
            <div className="reg-environment">{environment}</div>
          </div>
        )}
        <ProgressSteps progress={progress} />
        {late && (
          <div className="reg-note reg-note-warning" role="status">
            <PartialIcon />
            <span className="reg-note-text">Taking longer than expected. The file may have been rejected; check the pull request and the server log.</span>
          </div>
        )}
        {progress.rows.length > 0 && (
          <div className="reg-sources-block">
            <div id="reg-sources-label" className="reg-caption">
              Sources
            </div>
            <ul className="reg-sources" aria-labelledby="reg-sources-label">
              {progress.rows.map((row) => (
                <SourceCard key={row.id} row={row} now={now} />
              ))}
            </ul>
          </div>
        )}
        {!finished && !late && (
          <p className="reg-muted reg-small">
            {isNew
              ? "You can close this panel; the environment list keeps showing its progress."
              : "You can close this panel; the environment's Overview shows its sources."}
          </p>
        )}
      </div>
      <div className="reg-footer">
        {!finished && late && (
          <button type="button" className="reg-button reg-left" onClick={dismiss}>
            Dismiss
          </button>
        )}
        {!(finished && listed) && (
          <button type="button" className="reg-button" onClick={props.onClose}>
            Close
          </button>
        )}
        {listed && (
          <button type="button" className="reg-button reg-primary" onClick={props.onOpen}>
            Open environment
          </button>
        )}
      </div>
    </>
  );
}
