import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { createQueryClient } from "../api/query";
import { PermissionsContext, type Permissions } from "./permissions";

export function AppProviders(props: { children: ReactNode; queryClient?: QueryClient; permissions?: Permissions }) {
  const [client] = useState(() => props.queryClient ?? createQueryClient());
  const content = <QueryClientProvider client={client}>{props.children}</QueryClientProvider>;
  if (!props.permissions) return content;
  return <PermissionsContext.Provider value={props.permissions}>{content}</PermissionsContext.Provider>;
}
