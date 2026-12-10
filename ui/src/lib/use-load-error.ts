import { useState } from "react";

/**
 * The failure to show for a query that has no data, or undefined (it has data, or has not failed). A refetch
 * of such a query clears its error, so the last one is kept until an answer arrives.
 */
export function useLoadError(query: { data: unknown; error: unknown; errorUpdatedAt: number }): unknown {
  const [lastError, setLastError] = useState<unknown>(undefined);
  if (query.error && query.error !== lastError) setLastError(query.error);
  if (query.data !== undefined || query.errorUpdatedAt === 0) return undefined;
  return query.error ?? lastError;
}
