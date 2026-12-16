import { useRef } from "react";

/** Refetches every failed query among `queries`; a press while an earlier one is still in flight is ignored. */
export function useRetryFailed(queries: { isError: boolean; refetch: (o: { cancelRefetch: boolean }) => Promise<unknown> }[]) {
  const inFlight = useRef(false);
  return () => {
    if (inFlight.current) return;
    inFlight.current = true;
    void Promise.all(queries.filter((q) => q.isError).map((q) => q.refetch({ cancelRefetch: false }))).finally(() => {
      inFlight.current = false;
    });
  };
}
