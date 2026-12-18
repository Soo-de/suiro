import { problemCode, problemDetail } from "../../api/errors";
import { LoadError } from "../../components/load-error";
import type { usePathsUrl } from "./use-paths-url";

export function Unavailable() {
  return <div className="ui-card paths-card">This analysis is no longer available.</div>;
}

export function TakingLong() {
  return (
    <p className="paths-long ui-muted" role="status">
      This is taking longer than usual.
    </p>
  );
}

/** What stands in place of the paths after a failed request; `title` heads the errors that offer Retry. */
export function PathsError(props: {
  error: unknown;
  title: string;
  url: ReturnType<typeof usePathsUrl>;
  onRetry: () => void;
}) {
  const { error, title, url, onRetry } = props;
  const code = problemCode(error);
  if (code === "analysis-not-found") return <Unavailable />;
  if (code === "invalid-parameter") {
    return (
      <div className="ui-card paths-card">
        <span>{`The server did not accept a filter: ${problemDetail(error) ?? ""}`}</span>
        {url.hasFilterKeys && (
          <button type="button" className="ui-button" onClick={url.clear}>
            Clear filters
          </button>
        )}
      </div>
    );
  }
  return <LoadError title={title} error={error} onRetry={onRetry} />;
}
