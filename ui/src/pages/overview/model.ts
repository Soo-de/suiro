import { useState } from "react";
import { isApiError } from "../../api/errors";
import type { RegisteredSource } from "../../api/types";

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
