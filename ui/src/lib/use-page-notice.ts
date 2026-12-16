import type { UseQueryResult } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { describeError } from "../api/errors";
import type { AnalysisRef } from "../api/types";
import { formatSince, formatWhen } from "./time";

const NOTICE_MS = 10_000;

/**
 * The time of an analysis that arrived during this visit, for 10 s after it did. `baseline` is undefined while
 * the environment is unknown and null while it has no analysis; the first value seen is not news.
 */
function useArrivedAnalysis(baseline: AnalysisRef | null | undefined): string | undefined {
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

/**
 * The line beside a page's title: how old the data is when one of `polled` failed to refresh, else for a while
 * that a newer analysis arrived (see useArrivedAnalysis for `baseline`).
 */
export function usePageNotice(
  polled: readonly UseQueryResult[],
  baseline: AnalysisRef | null | undefined,
  now: Date,
): string | undefined {
  const arrived = useArrivedAnalysis(baseline);
  // A failed poll leaves the last answer on screen, so say how old it is.
  const outdated = polled.find((q) => q.data !== undefined && q.isError);
  if (outdated) return `${describeError(outdated.error)} Showing data from ${formatSince(outdated.dataUpdatedAt, now)}.`;
  return arrived && `Updated to the analysis from ${formatWhen(arrived, now)}`;
}
