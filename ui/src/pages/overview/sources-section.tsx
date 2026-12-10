import { describeError } from "../../api/errors";
import type { RegisteredSource, SourceList } from "../../api/types";
import { DashedIcon, DoneIcon, FailedIcon } from "../../components/icons";
import { formatFullTime, formatWhen } from "../../lib/time";
import { shortSha, sourceView } from "./model";
import { causeText, nextStep } from "./reasons";

/** "commit abc1234 · today 09:14" of the last read, each part only if known. */
function LastRead({ source, now }: { source: RegisteredSource; now: Date }) {
  const { revision, readAt } = source;
  return (
    <>
      {revision && (
        <>
          {"commit "}
          <span className="ov-mono" title={revision}>
            {shortSha(revision)}
          </span>
        </>
      )}
      {revision && readAt && " · "}
      {readAt && (
        <time dateTime={readAt} title={formatFullTime(readAt)}>
          {formatWhen(readAt, now)}
        </time>
      )}
    </>
  );
}

function State({ source, now }: { source: RegisteredSource; now: Date }) {
  const view = sourceView(source);
  if (view === "read") {
    return (
      <div className="ov-state">
        <DoneIcon />
        <span>
          <span className="ov-medium">Read</span>{" "}
          <span className="ov-muted">
            {"· "}
            <LastRead source={source} now={now} />
          </span>
        </span>
      </div>
    );
  }
  if (view === "not-read") {
    const next = nextStep(source.reason);
    const cause = causeText(source.reason, source.message);
    return (
      <>
        <div className="ov-state">
          <FailedIcon />
          <span title={`Not read · ${cause}`}>
            <span className="ov-strong">Not read</span>{" "}
            <span className="ov-muted">{`· ${cause}`}</span>
          </span>
        </div>
        {next && (
          <span className="ov-lb ov-state-note" title={next}>
            {next}
          </span>
        )}
        {(source.revision || source.readAt) && (
          <span className="ov-lb ov-state-note">
            {"Last read · "}
            <LastRead source={source} now={now} />
          </span>
        )}
      </>
    );
  }
  const label = view === "connecting" ? "Connecting" : view === "not-yet" ? "Not read yet" : source.state;
  return (
    <div className="ov-state">
      <DashedIcon />
      <span className="ov-muted">{label}</span>
    </div>
  );
}

function SourceLine({ text }: { text: string }) {
  return (
    <span className="ov-mono" title={text}>
      {text}
    </span>
  );
}

function Table({ items, now }: { items: RegisteredSource[]; now: Date }) {
  return (
    <div className="ov-card ov-table" role="table" aria-label="What was read">
      <div className="ov-row ov-sources-row ov-row-head" role="row">
        <span role="columnheader">Application</span>
        <span role="columnheader">Source</span>
        <span role="columnheader">State</span>
      </div>
      {items.map((s) => (
        <div key={s.id} className="ov-row ov-sources-row" role="row">
          <span className="ov-name" role="cell" title={s.id}>
            {s.id}
          </span>
          <div className="ov-stack" role="cell">
            <span className="ov-mono ov-muted" title={s.repoURL}>
              {s.repoURL}
            </span>
            <SourceLine text={`${s.path === "." ? "(root)" : s.path} · ${s.targetRevision}`} />
          </div>
          <div className="ov-stack" role="cell">
            <State source={s} now={now} />
          </div>
        </div>
      ))}
    </div>
  );
}

/**
 * The registered sources and how far each one was read: rows once `data` is there, else the error block for
 * `error`, else a skeleton. `waiting`: the environment has no analysis yet.
 */
export function SourcesSection(props: {
  data?: SourceList | undefined;
  error?: unknown;
  waiting?: boolean;
  now: Date;
  onRetry: () => void;
}) {
  const { data, error, waiting = false, now, onRetry } = props;
  let body;
  if (data) {
    body =
      data.items.length > 0 ? (
        <Table items={data.items} now={now} />
      ) : (
        <div className="ov-card ov-pad ov-muted">
          {waiting
            ? "No application is registered in this environment, so nothing is analyzed yet."
            : "No application is registered in this environment."}
        </div>
      );
  } else if (error !== undefined) {
    body = (
      <div className="ov-card ov-pad ov-stack ov-sources-error">
        <span className="ov-strong">Could not load what was read.</span>
        <span className="ov-muted">{describeError(error)}</span>
        <button type="button" className="ov-button" onClick={onRetry}>
          Retry
        </button>
      </div>
    );
  } else {
    body = <div className="ov-block ov-block-sources" aria-hidden="true" />;
  }
  return (
    <>
      <h2>What was read</h2>
      {body}
    </>
  );
}
