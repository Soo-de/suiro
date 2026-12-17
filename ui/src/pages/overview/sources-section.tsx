import { describeError } from "../../api/errors";
import type { RegisteredSource, SourceList } from "../../api/types";
import { DashedIcon, DoneIcon, FailedIcon } from "../../components/icons";
import { shortSha } from "../../lib/commit";
import { sourceName } from "../../lib/source-name";
import { formatFullTime, formatWhen } from "../../lib/time";
import { advice, explainSource } from "../../lib/reasons";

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
  const e = explainSource(source);
  if (!e) {
    // Read and fine, or bundle mode, which sends no state.
    if (!source.revision && !source.readAt) {
      return (
        <div className="ov-state">
          <DashedIcon />
          <span className="ui-muted">Not read yet</span>
        </div>
      );
    }
    return (
      <div className="ov-state">
        <DoneIcon />
        <span>
          <span className="ui-medium">Read</span>{" "}
          <span className="ui-muted">
            {"· "}
            <LastRead source={source} now={now} />
          </span>
        </span>
      </div>
    );
  }
  const state: string | undefined = source.state;
  const failed = state === "access-error" || state === "read-error";
  const line = advice(e);
  return (
    <>
      <div className="ov-state">
        {failed ? <FailedIcon /> : <DashedIcon />}
        <span className={failed ? "ov-strong" : "ui-muted"}>{e.what}</span>
      </div>
      {state === "connecting" && source.revision && (
        <span className="ov-lb ov-state-note">
          {"Last read · "}
          <LastRead source={source} now={now} />
        </span>
      )}
      {line && <span className="ov-state-note">{line}</span>}
      {e.detail && <span className="ov-lb ov-state-note">{e.detail}</span>}
    </>
  );
}

function SourceLine({ text }: { text: string }) {
  return (
    <span className="ov-mono" title={text}>
      {text}
    </span>
  );
}

function Table({ items, environment, now }: { items: RegisteredSource[]; environment: string; now: Date }) {
  return (
    <div className="ui-card ov-table" role="table" aria-label="What was read">
      <div className="ov-row ov-sources-row ov-row-head" role="row">
        <span role="columnheader">Application</span>
        <span role="columnheader">Source</span>
        <span role="columnheader">State</span>
      </div>
      {items.map((s) => (
        <div key={s.id} className="ov-row ov-sources-row" role="row">
          <span className="ov-name" role="cell" title={sourceName(s.id, environment)}>
            {sourceName(s.id, environment)}
          </span>
          <div className="ui-stack" role="cell">
            <span className="ov-mono ui-muted" title={s.repoURL}>
              {s.repoURL}
            </span>
            <SourceLine text={`${s.path === "." ? "(root)" : s.path} · ${s.targetRevision}`} />
          </div>
          <div className="ui-stack" role="cell">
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
  environment: string;
  data?: SourceList | undefined;
  error?: unknown;
  waiting?: boolean;
  now: Date;
  onRetry: () => void;
}) {
  const { environment, data, error, waiting = false, now, onRetry } = props;
  let body;
  if (data) {
    body =
      data.items.length > 0 ? (
        <Table items={data.items} environment={environment} now={now} />
      ) : (
        <div className="ui-card ov-pad ui-muted">
          {waiting
            ? "No application is registered in this environment, so nothing is analyzed yet."
            : "No application is registered in this environment."}
        </div>
      );
  } else if (error !== undefined) {
    body = (
      <div className="ui-card ov-pad ui-stack ov-sources-error">
        <span className="ov-strong">Could not load what was read.</span>
        <span className="ui-muted">{describeError(error)}</span>
        <button type="button" className="ui-button" onClick={onRetry}>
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
