import type { AnalysisSummary, Origin, RegisteredSource } from "../../api/types";
import { fileUrl, originText } from "../../lib/origin";

/** Where something is declared: a link to the file at the commit when there is one, plain text otherwise. */
export function Place({
  origin,
  summary,
  sources,
}: {
  origin: Origin | undefined;
  summary: AnalysisSummary;
  sources: readonly RegisteredSource[] | undefined;
}) {
  const text = originText(origin);
  if (!origin || !text) return null;
  const source = sources?.find((s) => s.id === origin.source);
  const href = fileUrl(origin, summary, source);
  const rendered = source !== undefined && source.render !== "plain" && origin.line !== undefined;
  return (
    <span className="paths-place">
      {href ? (
        <a className="paths-mono" href={href} target="_blank" rel="noreferrer">
          {text}
        </a>
      ) : (
        <span className="paths-mono">{text}</span>
      )}
      {origin.locator && <span className="ui-muted paths-mono">{` ${origin.locator}`}</span>}
      {rendered && <span className="ui-muted">{" line in the rendered output"}</span>}
    </span>
  );
}
