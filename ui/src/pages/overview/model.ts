import { useEffect, useState } from "react";
import { isApiError } from "../../api/errors";
import type { AnalysisRef, AnalysisSummary, Finding, RegisteredSource } from "../../api/types";

/** The second line of the page's load error card. */
export function loadErrorText(error: unknown): string {
  const base =
    isApiError(error) && error.kind === "http"
      ? `The server returned an error (HTTP ${error.status}).`
      : "The server did not answer.";
  return `${base} Try again in a moment.`;
}

/**
 * The failure to show for a query that has no data, or undefined. A refetch of such a query clears its error,
 * so the last one is kept until an answer arrives.
 */
export function useLoadError(query: { data: unknown; error: unknown; errorUpdatedAt: number }): unknown {
  const [lastError, setLastError] = useState<unknown>(undefined);
  if (query.error && query.error !== lastError) setLastError(query.error);
  if (query.data !== undefined || query.errorUpdatedAt === 0) return undefined;
  return query.error ?? lastError;
}

export type SourceView = "read" | "not-read" | "connecting" | "not-yet" | "other";

/** How a source's row reads. A failed state wins over an earlier read. */
export function sourceView(source: RegisteredSource): SourceView {
  const state: string | undefined = source.state;
  if (state === "access-error" || state === "read-error") return "not-read";
  if (state !== undefined && state !== "connected" && state !== "connecting") return "other";
  if (source.revision || source.readAt) return "read";
  return state === "connecting" ? "connecting" : "not-yet";
}

export const shortSha = (revision: string): string => revision.slice(0, 7);

/** The short commit of an analysis, only when all its inputs that name one name the same. */
export function commitOf(data: AnalysisSummary): string | undefined {
  const revisions = new Set(data.inputs.map((i) => i.revision).filter(Boolean));
  const [only] = revisions;
  return revisions.size === 1 && only ? shortSha(only) : undefined;
}

/** Sources were read, yet no workload came out of any of them. */
export function hasNoWorkloads(data: AnalysisSummary): boolean {
  return data.inputs.length > 0 && !data.endpoints.some((e) => e.kind === "workload");
}

const NOTICE_MS = 10_000;

/**
 * The time of an analysis that arrived during this visit, for 10 s after it did. `baseline` is undefined while
 * the environment is unknown and null while it has no analysis; the first value seen is not news.
 */
export function useArrivedAnalysis(baseline: AnalysisRef | null | undefined): string | undefined {
  const id = baseline === undefined ? undefined : (baseline?.id ?? null);
  const [seen, setSeen] = useState(id);
  const [arrived, setArrived] = useState<AnalysisRef>();
  if (id !== undefined && id !== seen) {
    setSeen(id);
    if (seen !== undefined && baseline) setArrived(baseline);
  }
  useEffect(() => {
    if (!arrived) return;
    const timer = setTimeout(() => setArrived(undefined), NOTICE_MS);
    return () => clearTimeout(timer);
  }, [arrived]);
  return arrived?.createdAt;
}

type Label = { text: string; note?: string };

const FINDING_KINDS = new Map([
  ["forbidden", { name: "Forbidden path", violated: "Forbidden path open" }],
  ["required", { name: "Required path", violated: "Required path closed" }],
  ["hygiene", { name: "Hygiene check", violated: "Hygiene check failed" }],
]);

/** A finding's kind and status in words; an unknown kind is returned as it is. */
export function findingLabel(finding: Finding): Label {
  const kind: string = finding.kind;
  const status: string = finding.status;
  if (kind === "unmatched") return { text: "Matches nothing" };
  const words = FINDING_KINDS.get(kind);
  if (!words) return { text: kind };
  if (status === "violated") return { text: words.violated };
  return status === "unverifiable" ? { text: words.name, note: "unverifiable" } : { text: words.name };
}

const UNEXAMINED = new Map<string, Label>([
  ["aws-layer", { text: "Cloud network", note: "no cloud layer registered" }],
  ["ipv6", { text: "IPv6", note: "the model covers IPv4 only" }],
  ["uncomputed-pairs", { text: "Some endpoint pairs", note: "no path is computed for them" }],
  ["host-firewall", { text: "Host firewall" }],
  ["application", { text: "Application layer" }],
  ["tls", { text: "TLS" }],
]);

export const unexaminedText = (value: string): Label => UNEXAMINED.get(value) ?? { text: value };
