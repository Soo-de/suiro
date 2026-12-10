import { isApiError } from "../../api/errors";

/** The second line of the page's load error card. */
export function loadErrorText(error: unknown): string {
  const base =
    isApiError(error) && error.kind === "http"
      ? `The server returned an error (HTTP ${error.status}).`
      : "The server did not answer.";
  return `${base} Try again in a moment.`;
}
