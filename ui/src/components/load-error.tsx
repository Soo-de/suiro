import { isApiError } from "../api/errors";
import { FailedIcon } from "./icons";
import "./page.css";

function loadErrorText(error: unknown): string {
  const base =
    isApiError(error) && error.kind === "http"
      ? `The server returned an error (HTTP ${error.status}).`
      : "The server did not answer.";
  return `${base} Try again in a moment.`;
}

/** The card shown in place of content that could not be loaded. */
export function LoadError({ title, error, onRetry }: { title: string; error: unknown; onRetry: () => void }) {
  return (
    <div className="ui-card ui-load-error" role="alert">
      <div className="ui-load-error-head">
        <FailedIcon className="ui-load-error-icon" />
        <p className="ui-load-error-title">{title}</p>
      </div>
      <p className="ui-muted">{loadErrorText(error)}</p>
      <button type="button" className="ui-button" onClick={onRetry}>
        Retry
      </button>
    </div>
  );
}
