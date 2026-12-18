import { problemCode } from "../../api/errors";
import type { Endpoint } from "../../api/types";
import { ENDPOINT_KEYS, type PathsRequest } from "../../lib/path-filter";

/** The endpoint filters the server rejected the request for, because the analysis does not have their key. */
export function unknownEndsOf(error: unknown, request: PathsRequest, index: ReadonlyMap<string, Endpoint>) {
  if (problemCode(error) !== "endpoint-not-found") return [];
  return ENDPOINT_KEYS.flatMap((key) => {
    const value = request.scoped[key];
    return value !== undefined && !index.has(value) ? [{ key, value }] : [];
  });
}
