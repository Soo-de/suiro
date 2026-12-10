export type Problem = { type?: string; title?: string; status?: number; detail?: string; code?: string };

/** `unreachable`: no usable answer from the server (network, timeout, or a gateway error not from the API). */
export type ApiError = { kind: "unreachable" } | { kind: "http"; status: number; problem?: Problem };

export function isApiError(e: unknown): e is ApiError {
  if (typeof e !== "object" || e === null) return false;
  const { kind, status } = e as { kind?: unknown; status?: unknown };
  return kind === "unreachable" || (kind === "http" && typeof status === "number");
}

/** One sentence for a failed request; anything that is not an HTTP answer reads as unreachable. */
export function describeError(e: unknown): string {
  return isApiError(e) && e.kind === "http"
    ? `The Suiro server returned an error (HTTP ${e.status}).`
    : "Can't reach the Suiro server.";
}
