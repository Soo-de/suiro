import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { describeError } from "../api/errors";
import { environmentsQuery } from "../api/queries";
import { DashedIcon, FailedIcon, PartialIcon } from "../components/icons";
import { formatWhen } from "../lib/time";
import { SuccessIcon } from "./icons";
import type { PanelState, UpdatePanelState } from "./panel-state";
import { removePendingRegistrations, usePendingRegistrations } from "./pending";
import { entryValues, followOf } from "./pending-entry";
import { ProgressSteps } from "./progress";
import type { SourceRow } from "./progress-model";
import { useClock, useRegistrationProgress } from "./use-progress";
import { normalize } from "./values";

const NEXT_STEP = {
  "access-error": "Check that Suiro's GitHub App is installed on this repository.",
  "read-error": "Check the branch or tag; the server log has details.",
};

const readLine = (row: SourceRow, now: Date) =>
  [row.revision && `commit ${row.revision.slice(0, 7)}`, row.readAt && formatWhen(row.readAt, now)].filter(Boolean);

function SourceStatus({ row, now }: { row: SourceRow; now: Date }) {
  if (row.status === "access-error" || row.status === "read-error") {
    const last = readLine(row, now);
    return (
      <>
        <div className="reg-source-status">
          <FailedIcon />
          {row.status === "access-error" ? "Access error" : "Read error"}
        </div>
        {row.message && <p>{row.message}</p>}
        <p>{NEXT_STEP[row.status]}</p>
        {last.length > 0 && <p className="reg-muted">{["Last read", ...last].join(" · ")}</p>}
      </>
    );
  }
  const label = {
    "not-listed": "Not read yet",
    unknown: "Status not available",
    connecting: "Connecting",
    read: ["Read", ...readLine(row, now)].join(" · "),
  }[row.status];
  return (
    <div className="reg-source-status">
      {row.status === "read" ? <SuccessIcon /> : <DashedIcon />}
      {label}
    </div>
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
  const list = useQuery(environmentsQuery());
  const now = useClock(list.dataUpdatedAt);
  const listed = list.data?.items.some((e) => e.name === environment) ?? false;
  const { finished, late, listError, sourcesError, applications } = progress;
  const sourcesGone = sourcesError?.kind === "http" && sourcesError.problem?.code === "environment-not-found";
  const canOpen = listed && !sourcesGone;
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
            <span>{`${describeError(listError)}${list.data ? " The progress may be out of date." : ""}`}</span>
          </div>
        )}
        {finished ? (
          <div className="reg-card">
            <SuccessIcon />
            <div>
              <h3>Registered</h3>
              <p>
                {applications === undefined
                  ? environment
                  : `${environment} · ${applications} ${applications === 1 ? "application" : "applications"}`}
              </p>
            </div>
          </div>
        ) : (
          <div>
            <div className="reg-muted">Environment</div>
            <div className="reg-environment">{environment}</div>
          </div>
        )}
        {late && (
          <div className="reg-note reg-note-warning" role="status">
            <PartialIcon />
            <span>Taking longer than expected. The file may have been rejected; check the pull request and the server log.</span>
          </div>
        )}
        <ProgressSteps progress={progress} now={now} />
        {progress.rows.length > 0 && (
          <ul className="reg-sources" aria-label="Sources">
            {progress.rows.map((row) => (
              <li key={row.id}>
                <div className="reg-source-name">{row.id}</div>
                <div className="reg-mono reg-muted">{`${row.repoURL} · ${row.path || "."} · ${row.targetRevision}`}</div>
                <SourceStatus row={row} now={now} />
              </li>
            ))}
          </ul>
        )}
        {!finished && !late && (
          <p className="reg-muted">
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
        {!(finished && canOpen) && (
          <button type="button" className="reg-button" onClick={props.onClose}>
            Close
          </button>
        )}
        {canOpen && (
          <button type="button" className="reg-button reg-primary" onClick={props.onOpen}>
            Open environment
          </button>
        )}
      </div>
    </>
  );
}
