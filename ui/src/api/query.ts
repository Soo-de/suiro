import { QueryClient } from "@tanstack/react-query";
import { isApiError } from "./errors";

const MAX_UNREACHABLE_RETRIES = 2;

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
