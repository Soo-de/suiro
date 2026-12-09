import { createContext, useContext } from "react";

export type Permissions = { canRegister: boolean };

/** Everyone may register until sign-in exists. */
export const PermissionsContext = createContext<Permissions>({ canRegister: true });

export function usePermissions(): Permissions {
  return useContext(PermissionsContext);
}
