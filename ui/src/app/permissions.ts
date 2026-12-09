import { createContext, useContext } from "react";

export type Permissions = { canRegister: boolean };

/** Everyone may register until sign-in exists. */
export const DEFAULT_PERMISSIONS: Permissions = { canRegister: true };

export const PermissionsContext = createContext<Permissions>(DEFAULT_PERMISSIONS);

export function usePermissions(): Permissions {
  return useContext(PermissionsContext);
}
