import type { AnalysisSummary } from "../api/types";

export const shortSha = (revision: string): string => revision.slice(0, 7);

/** The short commit of an analysis, only when all its inputs that name one name the same. */
export function commitOf(data: AnalysisSummary): string | undefined {
  const revisions = new Set(data.inputs.map((i) => i.revision).filter(Boolean));
  const [only] = revisions;
  return revisions.size === 1 && only ? shortSha(only) : undefined;
}
