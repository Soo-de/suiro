import type { ApiError, Problem } from "./errors";
import { isApiError } from "./errors";

export const REQUEST_TIMEOUT_MS = 15000;

const GATEWAY_STATUSES = new Set([502, 503, 504]);
const UNREACHABLE: ApiError = { kind: "unreachable" };

function buildUrl(path: string, query?: Record<string, string | number | undefined>): string {
  if (!query) return path;
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) {
    if (value !== undefined) params.append(key, String(value));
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
  const err: ApiError = problem === undefined ? { kind: "http", status: res.status } : { kind: "http", status: res.status, problem };
  throw err;
}

/**
 * GETs `path` and resolves with the parsed body of a 2xx answer. Rejects with an ApiError, except when the
 * caller's own signal aborts: then the abort error is passed through.
 */
export function apiGet<T>(
  path: string,
  query?: Record<string, string | number | undefined>,
  init?: { signal?: AbortSignal },
): Promise<T> {
  const controller = new AbortController();
  const callerSignal = init?.signal;
  const onAbort = () => controller.abort(callerSignal?.reason);
  if (callerSignal?.aborted) onAbort();
  else callerSignal?.addEventListener("abort", onAbort, { once: true });

  let timer: ReturnType<typeof setTimeout> | undefined;
  // The race, not only the abort signal, ends a request whose transport ignores the signal.
  const timeout = new Promise<never>((_, reject) => {
    timer = setTimeout(() => {
      controller.abort();
      reject(UNREACHABLE);
    }, REQUEST_TIMEOUT_MS);
  });

  return Promise.race([request<T>(buildUrl(path, query), controller.signal), timeout])
    .catch((e: unknown) => {
      if (isApiError(e)) throw e;
      if (callerSignal?.aborted) throw e;
      throw UNREACHABLE;
    })
    .finally(() => {
      clearTimeout(timer);
      callerSignal?.removeEventListener("abort", onAbort);
    });
}
