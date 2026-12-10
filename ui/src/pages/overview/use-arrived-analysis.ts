import { useEffect, useState } from "react";
import type { AnalysisRef } from "../../api/types";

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
