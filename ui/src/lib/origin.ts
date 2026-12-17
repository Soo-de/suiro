import type { AnalysisSummary, Origin, RegisteredSource } from "../api/types";

/** "file:line", "file", or undefined when the origin names no file. */
export function originText(origin?: Origin): string | undefined {
  if (!origin?.file) return undefined;
  return origin.line ? `${origin.file}:${origin.line}` : origin.file;
}

const GITHUB = /^(https:\/\/github\.com\/[^/]+\/[^/]+?)(?:\.git)?\/?$/;

/**
 * The GitHub page of the file at the commit the analysis read; undefined when any piece is missing. The line is
 * added only for plain sources, because for others it is a line of the rendered output.
 */
export function fileUrl(
  origin: Origin | undefined,
  summary: AnalysisSummary,
  source: RegisteredSource | undefined,
): string | undefined {
  if (!origin?.file || !source) return undefined;
  const repo = GITHUB.exec(source.repoURL)?.[1];
  const revision = summary.inputs.find((i) => i.key.source === origin.source)?.revision;
  if (!repo || !revision) return undefined;
  const path = origin.file.split("/").map(encodeURIComponent).join("/");
  const line = source.render === "plain" && origin.line ? `#L${origin.line}` : "";
  return `${repo}/blob/${revision}/${path}${line}`;
}
