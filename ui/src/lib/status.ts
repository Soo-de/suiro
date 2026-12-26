import type { AnalysisRef, AnalysisSummary, Environment } from "../api/types";

export type StatusKind = "reading" | "failed-first" | "failed-older" | "partial" | "done" | "other";

/** An environment's status, with the analysis refs that kind guarantees. */
export type Classified =
  | { kind: "reading" }
  | { kind: "failed-first"; attempt: AnalysisRef }
  | { kind: "failed-older"; attempt: AnalysisRef; baseline: AnalysisRef }
  | { kind: "partial" | "done" | "other"; baseline: AnalysisRef };

/** A failed latest attempt wins over the baseline; any other latest attempt is ignored. */
export function classify(env: Environment): Classified {
  const { baseline, latestAttempt } = env;
  if (latestAttempt?.status === "failed") {
    return baseline
      ? { kind: "failed-older", attempt: latestAttempt, baseline }
      : { kind: "failed-first", attempt: latestAttempt };
  }
  if (!baseline) return { kind: "reading" };
  const kind = baseline.status === "partial" ? "partial" : baseline.status === "done" ? "done" : "other";
  return { kind, baseline };
}

/** The status in words; a baseline status without a word of its own is returned as it is. */
export function statusLabel(c: Classified): string {
  switch (c.kind) {
    case "reading":
      return "Reading sources";
    case "failed-first":
    case "failed-older":
      return "Failed";
    case "partial":
      return "Partial";
    case "done":
      return "Done";
    case "other":
      return c.baseline.status;
  }
}

/** When the shown status happened: the failed attempt's time, else the baseline's; none while reading. */
export function statusTime(c: Classified): string | undefined {
  switch (c.kind) {
    case "reading":
      return undefined;
    case "failed-first":
    case "failed-older":
      return c.attempt.createdAt;
    default:
      return c.baseline.createdAt;
  }
}

export type Counts = { allow: number; deny: number; placement: number; unknown: number };

/** Paths per verdict, summed over all edges. */
export function countsOf(data: AnalysisSummary): Counts {
  const c: Counts = { allow: 0, deny: 0, placement: 0, unknown: 0 };
  for (const e of data.edges) {
    c.allow += e.verdicts.allow;
    c.deny += e.verdicts.deny;
    c.placement += e.verdicts.placement;
    c.unknown += e.verdicts.unknown;
  }
  return c;
}

/** Counts as the UI shows them: en-US grouping ("1,204"). */
export const formatCount = (n: number): string => n.toLocaleString("en-US");

export function totalOf(c: Counts): number {
  return c.allow + c.deny + c.placement + c.unknown;
}

export type LayersCell =
  | { kind: "skeleton" }
  | { kind: "none-yet" }
  | { kind: "unknown" }
  | { kind: "known"; kubernetes: boolean; aws: boolean };

/** The layers an analysis covered; "unknown" when it shows neither. */
export function layersOf(data: AnalysisSummary): LayersCell {
  const kubernetes = data.endpoints.some((e) => e.kind === "workload");
  const aws = !data.unexamined.includes("cloud-layer");
  return kubernetes || aws ? { kind: "known", kubernetes, aws } : { kind: "unknown" };
}

/** Case-insensitive substring match on the trimmed query; an empty query matches every name. */
export function matchesName(name: string, query: string): boolean {
  const q = query.trim().toLowerCase();
  return q === "" || name.toLowerCase().includes(q);
}
