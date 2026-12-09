import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { createQueryClient } from "../api/query";

export function AppProviders(props: { children: ReactNode; queryClient?: QueryClient }) {
  const [client] = useState(() => props.queryClient ?? createQueryClient());
  return <QueryClientProvider client={client}>{props.children}</QueryClientProvider>;
}
