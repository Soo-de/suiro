import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { createQueryClient } from "../api/query";
import { DEFAULT_PERMISSIONS, PermissionsContext, type Permissions } from "./permissions";

export function AppProviders(props: { children: ReactNode; queryClient?: QueryClient; permissions?: Permissions }) {
  const [client] = useState(() => props.queryClient ?? createQueryClient());
  return (
    <PermissionsContext.Provider value={props.permissions ?? DEFAULT_PERMISSIONS}>
      <QueryClientProvider client={client}>{props.children}</QueryClientProvider>
    </PermissionsContext.Provider>
  );
}
