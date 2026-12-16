import type { ApiError, Problem } from "./errors";
import { isApiError } from "./errors";

export const REQUEST_TIMEOUT_MS = 15000;

const GATEWAY_STATUSES = new Set([502, 503, 504]);
const UNREACHABLE: ApiError = { kind: "unreachable" };

/** A query parameter; an array is sent as its key once per element, in order, and an empty one not at all. */
export type QueryValue = string | number | readonly string[] | undefined;

function buildUrl(path: string, query?: Record<string, QueryValue>): string {
  if (!query) return path;
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) {
    if (value === undefined) continue;
    for (const one of typeof value === "object" ? value : [String(value)]) params.append(key, one);
  }
  const qs = params.toString();
  if (qs === "") return path;
  return path + (path.includes("?") ? "&" : "?") + qs;
}

async function readProblem(res: Response): Promise<Problem | undefined> {
  if (!(res.headers.get("content-type") ?? "").toLowerCase().includes("application/problem+json")) return undefined;
  try {
    const body: unknown = await res.json();
    return typeof body === "object" && body !== null ? (body as Problem) : undefined;
  } catch {
    return undefined;
  }
}

async function request<T>(url: string, signal: AbortSignal): Promise<T> {
  const res = await fetch(url, { headers: { Accept: "application/json" }, signal });
  if (res.ok) {
    const text = await res.text();
    return (text === "" ? undefined : JSON.parse(text)) as T;
  }
  const problem = await readProblem(res);
  if (problem === undefined && GATEWAY_STATUSES.has(res.status)) throw UNREACHABLE;
  const err: ApiError = { kind: "http", status: res.status };
  if (problem !== undefined) err.problem = problem;
  throw err;
}

type Deadline = {
  signal: AbortSignal;
  /** Rejects with `unreachable` once the timeout passes. */
  expired: Promise<never>;
  cleanup: () => void;
};

// Combines the caller's signal with a timeout into one signal; cleanup releases the timer and listener.
function withTimeout(callerSignal: AbortSignal | undefined, ms: number): Deadline {
  const controller = new AbortController();
  const onAbort = () => controller.abort(callerSignal?.reason);
  if (callerSignal?.aborted) onAbort();
  else callerSignal?.addEventListener("abort", onAbort, { once: true });

  let timer: ReturnType<typeof setTimeout> | undefined;
  const expired = new Promise<never>((_, reject) => {
    timer = setTimeout(() => {
      controller.abort();
      reject(UNREACHABLE);
    }, ms);
  });
  return {
    signal: controller.signal,
    expired,
    cleanup: () => {
      clearTimeout(timer);
      callerSignal?.removeEventListener("abort", onAbort);
    },
  };
}

/**
 * GETs `path` and resolves with the parsed body of a 2xx answer. Rejects with an ApiError, except when the
 * caller's own signal aborts: then the abort error is passed through.
 */
export function apiGet<T>(
  path: string,
  query?: Record<string, QueryValue>,
  init?: { signal?: AbortSignal },
): Promise<T> {
  const callerSignal = init?.signal;
  const deadline = withTimeout(callerSignal, REQUEST_TIMEOUT_MS);

  // The race, not only the abort signal, ends a request whose transport ignores the signal.
  return Promise.race([request<T>(buildUrl(path, query), deadline.signal), deadline.expired])
    .catch((e: unknown) => {
      if (isApiError(e)) throw e;
      if (callerSignal?.aborted) throw e;
      throw UNREACHABLE;
    })
    .finally(deadline.cleanup);
}
