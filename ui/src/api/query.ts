import { QueryClient } from "@tanstack/react-query";
import { isApiError } from "./errors";

const MAX_UNREACHABLE_RETRIES = 2;

/**
 * Returns a client that retries a query up to 2 times, and only when the server was unreachable; an `http`
 * error is an answer and is never retried. It does not refetch on window focus. Polling pauses while the tab
 * is hidden: `refetchIntervalInBackground: false` is the library default, spelled out so the policy survives
 * a change of default.
 */
export function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        retry: (failureCount, error) =>
          isApiError(error) && error.kind === "unreachable" && failureCount < MAX_UNREACHABLE_RETRIES,
        refetchOnWindowFocus: false,
        refetchIntervalInBackground: false,
      },
    },
  });
}
